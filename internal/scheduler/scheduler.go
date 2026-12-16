package scheduler

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/mtt-project/mtt/internal/config"
	"github.com/mtt-project/mtt/internal/db"
	"github.com/mtt-project/mtt/internal/fsutil"
	"github.com/mtt-project/mtt/internal/organizer"
	"github.com/mtt-project/mtt/internal/parser"
	"github.com/mtt-project/mtt/internal/washer"
)

type SSEEvent struct {
	Type      string    `json:"type"`
	Timestamp time.Time `json:"timestamp"`
	Payload   any       `json:"payload"`
}

// EventBus broadcasts live task updates and logs to SSE WebUI clients.
type EventBus struct {
	mu   sync.RWMutex
	subs map[chan SSEEvent]struct{}
}

func NewEventBus() *EventBus {
	return &EventBus{subs: make(map[chan SSEEvent]struct{})}
}

func (eb *EventBus) Subscribe() chan SSEEvent {
	ch := make(chan SSEEvent, 64)
	eb.mu.Lock()
	eb.subs[ch] = struct{}{}
	eb.mu.Unlock()
	return ch
}

func (eb *EventBus) Unsubscribe(ch chan SSEEvent) {
	eb.mu.Lock()
	delete(eb.subs, ch)
	eb.mu.Unlock()
	close(ch)
}

func (eb *EventBus) Publish(eventType string, payload any) {
	ev := SSEEvent{Type: eventType, Timestamp: time.Now(), Payload: payload}
	eb.mu.RLock()
	for ch := range eb.subs {
		select {
		case ch <- ev:
		default:
		}
	}
	eb.mu.RUnlock()
}

// Scheduler runs concurrent task workers with:
// - Per-number mutex locks (same number serial, different numbers parallel)
// - Multipart CD1-first master-slave coordination
// - Startup self-healing for interrupted tasks
// - Graceful drain on shutdown or batch cancellation
type Scheduler struct {
	store       *db.Store
	org         *organizer.Service
	washer      *washer.Service
	bus         *EventBus
	getSettings func() *config.RuntimeSettings

	onTaskDone func(task *db.Task, media *db.MediaItem)

	numLocks   *fsutil.PathLocker
	sem        chan struct{}
	cancelMu   sync.Mutex
	cancels    map[int64]context.CancelFunc
	wg         sync.WaitGroup
	rootCtx    context.Context
	rootCancel context.CancelFunc
	notifyCh   chan struct{}
}

func New(store *db.Store, org *organizer.Service, w *washer.Service, bus *EventBus, getSettings func() *config.RuntimeSettings) *Scheduler {
	workers := 3
	if rt := getSettings(); rt != nil && rt.WorkerCount > 0 {
		workers = rt.WorkerCount
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &Scheduler{
		store:       store,
		org:         org,
		washer:      w,
		bus:         bus,
		getSettings: getSettings,
		numLocks:    fsutil.NewPathLocker(),
		sem:         make(chan struct{}, workers),
		cancels:     make(map[int64]context.CancelFunc),
		rootCtx:     ctx,
		rootCancel:  cancel,
		notifyCh:    make(chan struct{}, 16),
	}
}

func (s *Scheduler) SetOnTaskDone(fn func(task *db.Task, media *db.MediaItem)) {
	s.onTaskDone = fn
}

func (s *Scheduler) Start() {
	// Crash self-healing: mark stale running tasks from abrupt shutdown as interrupted.
	if n, err := s.store.MarkRunningTasksInterrupted(); err == nil && n > 0 {
		s.store.AddEventLog("scheduler", "warn", fmt.Sprintf("recovered %d interrupted tasks after restart", n), nil)
	}
	s.wg.Add(1)
	go s.dispatchLoop()
	s.Wake()
}

// Stop gracefully cancels pending dispatch and waits up to 30s for active disk writes to drain.
func (s *Scheduler) Stop() {
	s.rootCancel()
	done := make(chan struct{})
	go func() {
		s.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(30 * time.Second):
	}
}

func (s *Scheduler) Wake() {
	select {
	case s.notifyCh <- struct{}{}:
	default:
	}
}

func (s *Scheduler) EnqueueOrganize(libID int64, sourcePath, manualNumber, overrideURL string, dryRun bool) (*db.Task, error) {
	rt := s.getSettings()
	cleanerCfg := parser.CleanerConfig{
		Words:          rt.CleanerWords,
		Regexes:        rt.CleanerRegexes,
		JunkExtensions: rt.JunkExtensions,
		JunkKeywords:   rt.JunkKeywords,
	}
	parsed := parser.ParsePath(sourcePath, cleanerCfg)
	fp := computeFingerprint(sourcePath)

	t, err := s.store.CreateTask(&db.Task{
		LibraryID:         libID,
		TaskType:          "organize",
		Status:            "pending",
		ParsedNumber:      parsed.Number,
		ManualNumber:      manualNumber,
		OverrideURL:       overrideURL,
		SourcePath:        sourcePath,
		SourceFingerprint: fp,
		DryRun:            dryRun,
	})
	if err != nil {
		return nil, err
	}
	s.bus.Publish("task_created", t)
	s.Wake()
	return t, nil
}

// EnqueueBatch prioritizes CD1 parts before CD2+ in the same batch so multipart
// movies cleanly share CD1's metadata, translation, cover, and stills.
func (s *Scheduler) EnqueueBatch(libID int64, paths []string, dryRun bool) ([]*db.Task, error) {
	rt := s.getSettings()
	cleanerCfg := parser.CleanerConfig{
		Words:          rt.CleanerWords,
		Regexes:        rt.CleanerRegexes,
		JunkExtensions: rt.JunkExtensions,
		JunkKeywords:   rt.JunkKeywords,
	}
	type item struct {
		path string
		part int
	}
	ordered := make([]item, 0, len(paths))
	for _, p := range paths {
		pr := parser.ParsePath(p, cleanerCfg)
		ordered = append(ordered, item{path: p, part: pr.PartIndex})
	}
	sort.SliceStable(ordered, func(i, j int) bool {
		if ordered[i].part != ordered[j].part {
			return ordered[i].part < ordered[j].part
		}
		return ordered[i].path < ordered[j].path
	})

	var created []*db.Task
	for _, it := range ordered {
		t, err := s.EnqueueOrganize(libID, it.path, "", "", dryRun)
		if err == nil {
			created = append(created, t)
		}
	}
	return created, nil
}

// CancelTasks gracefully cancels pending or running tasks by explicit IDs.
func (s *Scheduler) CancelTasks(ids []int64) int {
	cancelled := 0
	for _, id := range ids {
		s.cancelMu.Lock()
		fn, running := s.cancels[id]
		s.cancelMu.Unlock()
		if running && fn != nil {
			fn()
			cancelled++
			continue
		}
		if t, err := s.store.GetTask(id); err == nil && t.Status == "pending" {
			t.Status = "cancelled"
			t.FinishedAt = time.Now()
			_ = s.store.UpdateTask(t)
			s.bus.Publish("task_updated", t)
			cancelled++
		}
	}
	return cancelled
}

func (s *Scheduler) dispatchLoop() {
	defer s.wg.Done()
	ticker := time.NewTicker(3 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-s.rootCtx.Done():
			return
		case <-s.notifyCh:
		case <-ticker.C:
		}

		pending, err := s.store.ListPendingTasks(32)
		if err != nil || len(pending) == 0 {
			continue
		}
		for _, task := range pending {
			if s.rootCtx.Err() != nil {
				return
			}
			select {
			case s.sem <- struct{}{}:
			case <-s.rootCtx.Done():
				return
			}

			// Claim task immediately before spawning worker.
			t := task
			t.Status = "running"
			t.ErrorMsg = ""
			if err := s.store.UpdateTask(&t); err != nil {
				<-s.sem
				continue
			}
			s.bus.Publish("task_updated", t)

			s.wg.Add(1)
			go func(job db.Task) {
				defer s.wg.Done()
				defer func() { <-s.sem }()
				s.runTask(&job)
			}(t)
		}
	}
}

func (s *Scheduler) runTask(t *db.Task) {
	ctx, cancel := context.WithCancel(s.rootCtx)
	s.cancelMu.Lock()
	s.cancels[t.ID] = cancel
	s.cancelMu.Unlock()
	defer func() {
		cancel()
		s.cancelMu.Lock()
		delete(s.cancels, t.ID)
		s.cancelMu.Unlock()
	}()

	logFn := func(msg string) {
		stamped := fmt.Sprintf("[%s] %s\n", time.Now().Format("15:04:05"), msg)
		t.LogText += stamped
		_ = s.store.AppendTaskLog(t.ID, msg)
		s.bus.Publish("task_log", map[string]any{"task_id": t.ID, "message": msg})
	}

	// Acquire per-number lock: different numbers run concurrently, same number runs serially!
	lockKey := strings.ToUpper(strings.TrimSpace(t.ManualNumber))
	if lockKey == "" {
		lockKey = strings.ToUpper(strings.TrimSpace(t.ParsedNumber))
	}
	if lockKey == "" {
		lockKey = t.SourcePath
	}
	unlock := s.numLocks.Lock("num:" + lockKey)
	defer unlock()

	lib, err := s.store.GetLibrary(t.LibraryID)
	if err != nil {
		s.finishTask(t, "failed", fmt.Sprintf("library %d not found: %v", t.LibraryID, err), nil)
		return
	}

	rt := s.getSettings()
	cleanerCfg := parser.CleanerConfig{
		Words:          rt.CleanerWords,
		Regexes:        rt.CleanerRegexes,
		JunkExtensions: rt.JunkExtensions,
		JunkKeywords:   rt.JunkKeywords,
	}
	parsed := parser.ParsePath(t.SourcePath, cleanerCfg)
	if t.ManualNumber == "" && parsed.Number != "" {
		t.ParsedNumber = parsed.Number
	}

	// Wash pre-check (short-circuit low-priority incoming BEFORE hitting MetaTube!)
	var pendingWash *washer.PlanItem
	if !t.DryRun && s.washer != nil && lib.WashPolicy.Enabled {
		wi, _ := s.washer.EvaluateIncoming(lib, t.SourcePath, parsed)
		if wi != nil {
			switch wi.Action {
			case "skip", "protected":
				logFn("wash pre-check: " + wi.Reason)
				planBytes, _ := json.Marshal(wi)
				t.PlanDiffJSON = string(planBytes)
				s.finishTask(t, "skipped", wi.Reason, nil)
				return
			case "upgrade":
				pendingWash = wi
				logFn("wash upgrade eligible: " + wi.Reason)
			}
		}
	}

	// Multipart CD2+ lookup: if partIndex > 1 and CD1 already exists in DB, reuse its master metadata!
	var sharedPrimary *db.MediaItem
	if parsed.PartIndex > 1 && parsed.Number != "" {
		if existing, err := s.store.FindMediaByNumber(parsed.Number); err == nil {
			for i := range existing {
				if existing[i].PartIndex == 1 || existing[i].PartIndex == 0 {
					sharedPrimary = &existing[i]
					break
				}
			}
		}
	}

	var preArchivedTrashID int64
	var beforePlace func(targetPath string) error
	if pendingWash != nil && lib.WashPolicy.AutoApply {
		beforePlace = func(targetPath string) error {
			if strings.EqualFold(fsutil.NormalizePathKey(targetPath), fsutil.NormalizePathKey(pendingWash.Existing.Path)) {
				tid, err := s.washer.ArchiveBeforeSamePathReplace(*pendingWash, lib.TargetDir, lib.WashPolicy.TrashDirOverride)
				if err != nil {
					return err
				}
				preArchivedTrashID = tid
			}
			return nil
		}
	}

	out, err := s.org.Organize(ctx, organizer.OrganizeRequest{
		Library:          lib,
		SourcePath:       t.SourcePath,
		ManualNumber:     t.ManualNumber,
		OverrideURL:      t.OverrideURL,
		DryRun:           t.DryRun,
		SharedPrimary:    sharedPrimary,
		BeforePlaceVideo: beforePlace,
		LogFn:            logFn,
	})
	if err != nil {
		if preArchivedTrashID > 0 {
			s.washer.RollbackTrash(preArchivedTrashID)
		}
		status := "failed"
		if ctx.Err() != nil {
			status = "cancelled"
		}
		logFn("error: " + err.Error())
		s.finishTask(t, status, err.Error(), nil)
		return
	}

	if out.Plan != nil {
		b, _ := json.Marshal(out.Plan)
		t.PlanDiffJSON = string(b)
		t.TargetPath = out.Plan.TargetVideo
	}
	if out.Media != nil {
		t.MediaItemID = out.Media.ID
		t.TargetPath = out.Media.VideoPath
		t.ParsedNumber = out.Media.NumberNorm

		// Execute wash old-version retirement AFTER new version succeeded cleanly!
		if pendingWash != nil && lib.WashPolicy.AutoApply {
			pendingWash.Incoming.Path = out.Media.VideoPath
			pendingWash.Incoming.MediaID = out.Media.ID
			if err := s.washer.ExecuteUpgrade(ctx, *pendingWash, lib.TargetDir, lib.WashPolicy.TrashDirOverride); err != nil {
				logFn("wash archive warning: " + err.Error())
			} else {
				logFn("wash archived replaced old version to same-device trash")
			}
		}
	}

	// Optional junk cleanup in source dir (only when library explicitly enables cleanup_junk).
	if !t.DryRun && lib.CleanupJunk && s.washer != nil {
		if cleaned, err := s.washer.CleanupJunkFiles(lib, filepath.Dir(t.SourcePath), false); err == nil && len(cleaned) > 0 {
			logFn(fmt.Sprintf("archived %d junk files to trash", len(cleaned)))
		}
	}

	finalStatus := "success"
	errMsg := ""
	if out.TranslationPartial {
		finalStatus = "translation_failed"
		errMsg = "metadata organized, but translation failed (original text preserved)"
	}
	logFn("completed: " + t.TargetPath)
	s.finishTask(t, finalStatus, errMsg, out.Media)
}

func (s *Scheduler) finishTask(t *db.Task, status, errMsg string, media *db.MediaItem) {
	t.Status = status
	t.ErrorMsg = errMsg
	t.FinishedAt = time.Now()
	_ = s.store.UpdateTask(t)
	s.bus.Publish("task_updated", t)
	if s.onTaskDone != nil {
		s.onTaskDone(t, media)
	}
}

func computeFingerprint(path string) string {
	fi, err := os.Stat(path)
	if err != nil {
		return path
	}
	return fmt.Sprintf("%d:%d", fi.Size(), fi.ModTime().Unix())
}
