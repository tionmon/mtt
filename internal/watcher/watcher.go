package watcher

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/fsnotify/fsnotify"
	"github.com/mtt-project/mtt/internal/config"
	"github.com/mtt-project/mtt/internal/db"
	"github.com/mtt-project/mtt/internal/fsutil"
	"github.com/mtt-project/mtt/internal/parser"
	"github.com/mtt-project/mtt/internal/scheduler"
)

// ValidateLibraryPaths ensures non-inplace target_dir and metadata_dir are never nested inside source_dir.
func ValidateLibraryPaths(lib *db.Library) error {
	if strings.TrimSpace(lib.SourceDir) == "" {
		return errors.New("source_dir is required")
	}
	if strings.EqualFold(lib.OrganizeMode, "inplace") {
		return nil
	}
	absSrc, err := filepath.Abs(filepath.Clean(lib.SourceDir))
	if err != nil {
		return err
	}
	checkOverlap := func(label, dst string) error {
		if strings.TrimSpace(dst) == "" {
			return nil
		}
		absDst, err := filepath.Abs(filepath.Clean(dst))
		if err != nil {
			return err
		}
		if strings.EqualFold(absSrc, absDst) {
			return fmt.Errorf("%s (%s) cannot equal source_dir in %s mode", label, absDst, lib.OrganizeMode)
		}
		rel, err := filepath.Rel(absSrc, absDst)
		if err == nil && rel != "." && !strings.HasPrefix(rel, "..") {
			return fmt.Errorf("%s (%s) cannot be nested inside monitored source_dir (%s)", label, absDst, absSrc)
		}
		return nil
	}
	if err := checkOverlap("target_dir", lib.TargetDir); err != nil {
		return err
	}
	if err := checkOverlap("metadata_dir", lib.MetadataDir); err != nil {
		return err
	}
	return nil
}

type Service struct {
	store       *db.Store
	sched       *scheduler.Scheduler
	getSettings func() *config.RuntimeSettings

	mu      sync.Mutex
	cancels map[int64]context.CancelFunc
	rootCtx context.Context
	cancel  context.CancelFunc
}

func NewService(store *db.Store, sched *scheduler.Scheduler, getSettings func() *config.RuntimeSettings) *Service {
	ctx, cancel := context.WithCancel(context.Background())
	return &Service{
		store:       store,
		sched:       sched,
		getSettings: getSettings,
		cancels:     make(map[int64]context.CancelFunc),
		rootCtx:     ctx,
		cancel:      cancel,
	}
}

func (s *Service) Start() {
	_ = s.Reload()
}

func (s *Service) Stop() {
	s.cancel()
	s.mu.Lock()
	for id, fn := range s.cancels {
		fn()
		delete(s.cancels, id)
	}
	s.mu.Unlock()
}

func (s *Service) Reload() error {
	libs, err := s.store.ListLibraries()
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	for id, fn := range s.cancels {
		fn()
		delete(s.cancels, id)
	}
	for _, lib := range libs {
		if !lib.Enabled || lib.WatchMode == "off" {
			continue
		}
		if err := ValidateLibraryPaths(&lib); err != nil {
			s.store.AddEventLog("watcher", "error", fmt.Sprintf("library %s skipped: %v", lib.Name, err), nil)
			continue
		}
		l := lib
		lCtx, lCancel := context.WithCancel(s.rootCtx)
		s.cancels[l.ID] = lCancel
		if l.WatchMode == "fsnotify" {
			go s.runFSNotify(lCtx, l)
		} else {
			go s.runPoll(lCtx, l)
		}
	}
	return nil
}

// ScanLibrary walks lib.SourceDir once, honoring exclude_dirs, junk filter, and dryRun.
func (s *Service) ScanLibrary(lib *db.Library, dryRun bool) ([]*db.Task, error) {
	return s.ScanPath(lib, lib.SourceDir, dryRun)
}

// ScanPath walks targetPath (either lib.SourceDir, a specific subfolder inside it, or a single file)
// and enqueues unorganized video/STRM candidates. Safely skips trailers/, extras/, extrafanart/,
// hidden directories, *-trailer.strm files, and already-processed fingerprints.
func (s *Service) ScanPath(lib *db.Library, targetPath string, dryRun bool) ([]*db.Task, error) {
	if err := ValidateLibraryPaths(lib); err != nil {
		return nil, err
	}
	if !isMountReady(lib.SourceDir) {
		return nil, fmt.Errorf("source directory %q is unavailable or mount not ready", lib.SourceDir)
	}
	root := strings.TrimSpace(targetPath)
	if root == "" {
		root = lib.SourceDir
	}
	absSrc, err := filepath.Abs(filepath.Clean(lib.SourceDir))
	if err != nil {
		return nil, err
	}
	absTarget, err := filepath.Abs(filepath.Clean(root))
	if err != nil {
		return nil, err
	}
	rel, err := filepath.Rel(absSrc, absTarget)
	if err != nil || strings.HasPrefix(rel, "..") {
		return nil, fmt.Errorf("scan target %q is outside library source_dir %q", absTarget, absSrc)
	}
	if _, err := os.Stat(absTarget); err != nil {
		// If a specific file was just deleted or moved, fall back gracefully to parent if inside SourceDir
		parent := filepath.Dir(absTarget)
		pRel, pErr := filepath.Rel(absSrc, parent)
		if pErr == nil && !strings.HasPrefix(pRel, "..") {
			if _, stErr := os.Stat(parent); stErr == nil {
				absTarget = parent
			} else {
				return []*db.Task{}, nil
			}
		} else {
			return []*db.Task{}, nil
		}
	}

	rt := s.getSettings()
	cleanerCfg := parser.CleanerConfig{
		Words:          rt.CleanerWords,
		Regexes:        rt.CleanerRegexes,
		JunkExtensions: rt.JunkExtensions,
		JunkKeywords:   rt.JunkKeywords,
	}

	var candidates []string
	err = filepath.WalkDir(absTarget, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		name := d.Name()
		lowerName := strings.ToLower(name)
		if d.IsDir() {
			if path != absSrc {
				if lowerName == ".mtt-trash" || lowerName == "trailers" || lowerName == "extrafanart" || lowerName == "extras" || strings.HasPrefix(name, ".") {
					return filepath.SkipDir
				}
			}
			if isExcludedDir(path, lib.ExcludeDirs) {
				return filepath.SkipDir
			}
			return nil
		}
		if isTempDownloadFile(name) || isTrailerSidecarFile(lowerName) {
			return nil
		}
		fi, err := d.Info()
		if err != nil {
			return nil
		}
		cls := parser.ClassifyFile(path, fi.Size(), lib.MinVideoSizeMB, cleanerCfg)
		if !cls.Keep || (cls.Kind != "video" && cls.Kind != "strm") {
			return nil
		}
		fp := fmt.Sprintf("%d:%d", fi.Size(), fi.ModTime().Unix())
		if !dryRun {
			if done, _ := s.store.HasActiveOrDoneFingerprint(path, fp); done {
				return nil
			}
		}
		candidates = append(candidates, path)
		return nil
	})
	if err != nil {
		return nil, err
	}
	if len(candidates) == 0 {
		return []*db.Task{}, nil
	}
	return s.sched.EnqueueBatch(lib.ID, candidates, dryRun)
}

func isTrailerSidecarFile(lowerName string) bool {
	ext := filepath.Ext(lowerName)
	stem := strings.TrimSuffix(lowerName, ext)
	return strings.HasSuffix(stem, "-trailer") || strings.HasSuffix(stem, "_trailer") || stem == "trailer"
}

func (s *Service) runPoll(ctx context.Context, lib db.Library) {
	interval := time.Duration(lib.PollIntervalSec) * time.Second
	if interval < 10*time.Second {
		interval = 10 * time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		// Never cache transient mount failures permanently: re-probe every tick.
		if isMountReady(lib.SourceDir) {
			_, _ = s.ScanLibrary(&lib, false)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (s *Service) runFSNotify(ctx context.Context, lib db.Library) {
	// Wait until delayed FUSE mount becomes ready without giving up permanently.
	for !isMountReady(lib.SourceDir) {
		select {
		case <-ctx.Done():
			return
		case <-time.After(10 * time.Second):
		}
	}

	fw, err := fsnotify.NewWatcher()
	if err != nil {
		s.runPoll(ctx, lib)
		return
	}
	defer fw.Close()

	addDirTree := func(root string) {
		_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
			if err != nil || !d.IsDir() {
				return nil
			}
			if d.Name() == ".mtt-trash" || isExcludedDir(p, lib.ExcludeDirs) {
				return filepath.SkipDir
			}
			_ = fw.Add(p)
			return nil
		})
	}
	addDirTree(lib.SourceDir)

	pending := make(map[string]time.Time)
	var mu sync.Mutex

	flushTicker := time.NewTicker(3 * time.Second)
	defer flushTicker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case ev, ok := <-fw.Events:
			if !ok {
				return
			}
			if ev.Has(fsnotify.Create) || ev.Has(fsnotify.Write) || ev.Has(fsnotify.Rename) {
				if fi, err := os.Stat(ev.Name); err == nil && fi.IsDir() {
					// Support moving an entire folder containing videos into monitored directory.
					addDirTree(ev.Name)
					_, _ = s.ScanLibrary(&lib, false)
					continue
				}
				if parser.IsVideoOrSTRM(ev.Name) && !isTempDownloadFile(filepath.Base(ev.Name)) {
					mu.Lock()
					pending[fsutil.NormalizeNFC(ev.Name)] = time.Now()
					mu.Unlock()
				}
			}
		case <-flushTicker.C:
			var ready []string
			now := time.Now()
			mu.Lock()
			for p, last := range pending {
				if now.Sub(last) >= 4*time.Second {
					ready = append(ready, p)
					delete(pending, p)
				}
			}
			mu.Unlock()
			if len(ready) > 0 {
				_, _ = s.sched.EnqueueBatch(lib.ID, ready, false)
			}
		case <-fw.Errors:
		}
	}
}

func isMountReady(dir string) bool {
	fi, err := os.Stat(dir)
	if err != nil || !fi.IsDir() {
		return false
	}
	return true
}

func isExcludedDir(path string, excludes []string) bool {
	clean := strings.ToLower(filepath.Clean(path))
	base := strings.ToLower(filepath.Base(path))
	for _, ex := range excludes {
		ex = strings.ToLower(strings.TrimSpace(ex))
		if ex == "" {
			continue
		}
		if base == ex || clean == filepath.Clean(ex) || strings.HasPrefix(clean, filepath.Clean(ex)+string(os.PathSeparator)) {
			return true
		}
	}
	return false
}

func isTempDownloadFile(name string) bool {
	lower := strings.ToLower(name)
	return strings.HasSuffix(lower, ".!qb") ||
		strings.HasSuffix(lower, ".part") ||
		strings.HasSuffix(lower, ".tmp") ||
		strings.HasSuffix(lower, ".crdownload") ||
		strings.HasPrefix(lower, ".")
}
