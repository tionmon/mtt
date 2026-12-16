package washer

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/mtt-project/mtt/internal/config"
	"github.com/mtt-project/mtt/internal/db"
	"github.com/mtt-project/mtt/internal/fsutil"
	"github.com/mtt-project/mtt/internal/organizer"
	"github.com/mtt-project/mtt/internal/parser"
	"github.com/mtt-project/mtt/internal/trash"
)

type CandidateSummary struct {
	MediaID       int64  `json:"media_id,omitempty"`
	Path          string `json:"path"`
	Resolution    string `json:"resolution"`
	SubKind       string `json:"sub_kind"`
	IsUncensored  bool   `json:"is_uncensored"`
	FileSize      int64  `json:"file_size"`
	Score         int    `json:"score"`
	HardlinkCount uint64 `json:"hardlink_count,omitempty"`
}

type PlanItem struct {
	Number           string           `json:"number"`
	Action           string           `json:"action"` // upgrade | skip | coexist | protected
	Reason           string           `json:"reason"`
	Incoming         CandidateSummary `json:"incoming"`
	Existing         CandidateSummary `json:"existing"`
	InheritSubtitles []string         `json:"inherit_subtitles,omitempty"`
	Warnings         []string         `json:"warnings,omitempty"`
}

type Plan struct {
	PlanID    string     `json:"plan_id"`
	LibraryID int64      `json:"library_id"`
	CreatedAt time.Time  `json:"created_at"`
	Items     []PlanItem `json:"items"`
	Summary   struct {
		UpgradeCount     int `json:"upgrade_count"`
		SkipCount        int `json:"skip_count"`
		CoexistCount     int `json:"coexist_count"`
		ProtectedCount   int `json:"protected_count"`
		HardlinkWarnings int `json:"hardlink_warnings"`
	} `json:"summary"`
}

type Service struct {
	store       *db.Store
	trashSvc    *trash.Service
	orgSvc      *organizer.Service
	getSettings func() *config.RuntimeSettings

	mu    sync.Mutex
	plans map[string]*Plan
}

func NewService(store *db.Store, trashSvc *trash.Service, orgSvc *organizer.Service, getSettings func() *config.RuntimeSettings) *Service {
	return &Service{
		store:       store,
		trashSvc:    trashSvc,
		orgSvc:      orgSvc,
		getSettings: getSettings,
		plans:       make(map[string]*Plan),
	}
}

// EvaluateIncoming checks an incoming file against existing media_items BEFORE scraping
// (enabling zero-network short-circuiting for lower-priority duplicates).
func (s *Service) EvaluateIncoming(lib *db.Library, srcPath string, parsed parser.ParseResult) (*PlanItem, error) {
	if !lib.WashPolicy.Enabled || parsed.Number == "" {
		return nil, nil
	}
	existing, err := s.store.FindMediaByNumber(parsed.Number)
	if err != nil || len(existing) == 0 {
		return nil, nil
	}

	// Self-scrape guard: if srcPath matches an existing item's video_path, NEVER self-delete!
	cleanSrc := fsutil.NormalizePathKey(srcPath)
	for _, ex := range existing {
		if strings.EqualFold(fsutil.NormalizePathKey(ex.VideoPath), cleanSrc) {
			return nil, nil
		}
		// Multipart siblings (e.g., cd1 already exists, incoming is cd2) must NOT trigger wash!
		if parsed.PartIndex > 0 && ex.PartIndex > 0 && ex.PartIndex != parsed.PartIndex {
			return nil, nil
		}
	}

	bestEx := existing[0]
	for _, ex := range existing[1:] {
		if ex.QualityScore > bestEx.QualityScore {
			bestEx = ex
		}
	}

	srcMeta, err := fsutil.StatMeta(srcPath)
	if err != nil {
		return nil, err
	}
	exMeta, _ := fsutil.StatMeta(bestEx.VideoPath)

	inSub := "none"
	if parsed.HasChineseSub {
		inSub = "embedded"
	} else if len(findExternalSubtitles(srcPath)) > 0 {
		inSub = "external"
	}

	var inheritableSubs []string
	effectiveInSub := inSub
	if lib.WashPolicy.InheritSubtitles && inSub == "none" && bestEx.VideoPath != "" {
		inheritableSubs = findExternalSubtitles(bestEx.VideoPath)
		if len(inheritableSubs) > 0 {
			// Incoming file will losslessly inherit the existing external subtitle, so score it fairly!
			effectiveInSub = "external"
		}
	}

	inScore := organizer.ComputeQualityScore(parsed.Resolution, effectiveInSub, parsed.IsUncensored, srcMeta.Size, lib.WashPolicy)
	exScore := bestEx.QualityScore
	if exScore == 0 {
		exScore = organizer.ComputeQualityScore(bestEx.Resolution, bestEx.SubKind, bestEx.IsUncensored, bestEx.FileSize, lib.WashPolicy)
	}

	item := &PlanItem{
		Number: parsed.Number,
		Incoming: CandidateSummary{
			Path:          srcPath,
			Resolution:    parsed.Resolution,
			SubKind:       inSub,
			IsUncensored:  parsed.IsUncensored,
			FileSize:      srcMeta.Size,
			Score:         inScore,
			HardlinkCount: srcMeta.HardlinkCount,
		},
		Existing: CandidateSummary{
			MediaID:       bestEx.ID,
			Path:          bestEx.VideoPath,
			Resolution:    bestEx.Resolution,
			SubKind:       bestEx.SubKind,
			IsUncensored:  bestEx.IsUncensored,
			FileSize:      bestEx.FileSize,
			Score:         exScore,
			HardlinkCount: exMeta.HardlinkCount,
		},
	}

	// Whitelist protection check on existing file
	if matchesWhitelist(bestEx.VideoPath, lib.WashWhitelist) {
		item.Action = "protected"
		item.Reason = "已有旧版命中洗版白名单，已保护不替换"
		return item, nil
	}

	if exMeta.HardlinkCount > 1 {
		item.Warnings = append(item.Warnings, fmt.Sprintf("旧文件存在硬链接(nlink=%d)，回收仅移动媒体库链接，不影响原始保种文件", exMeta.HardlinkCount))
	}

	if inScore <= exScore {
		if lib.WashPolicy.KeepVersions > 0 && len(existing) < lib.WashPolicy.KeepVersions {
			item.Action = "coexist"
			item.Reason = fmt.Sprintf("允许最多保留 %d 个版本，当前并存入库", lib.WashPolicy.KeepVersions)
		} else {
			item.Action = "skip"
			item.Reason = fmt.Sprintf("新版评分(%d) <= 已有旧版评分(%d)，自动跳过", inScore, exScore)
		}
		return item, nil
	}

	item.Action = "upgrade"
	item.Reason = fmt.Sprintf("新版评分(%d) > 已有旧版评分(%d)，建议洗版升级", inScore, exScore)

	// Detect external subtitles on existing version eligible for lossless inheritance
	if len(inheritableSubs) > 0 {
		item.InheritSubtitles = inheritableSubs
	}
	return item, nil
}

// BuildLibraryDedupPlan scans existing media_items in a library (or all libraries)
// for duplicate normalized numbers and builds a Dry-Run WashPlan.
func (s *Service) BuildLibraryDedupPlan(libraryID int64) (*Plan, error) {
	items, _, err := s.store.ListMediaItems(db.MediaFilter{LibraryID: libraryID, Page: 1, PageSize: 200})
	if err != nil {
		return nil, err
	}
	var lib *db.Library
	if libraryID > 0 {
		lib, _ = s.store.GetLibrary(libraryID)
	}
	policy := db.DefaultWashPolicy()
	var whitelist []string
	if lib != nil {
		policy = lib.WashPolicy
		whitelist = lib.WashWhitelist
	}

	groups := make(map[string][]db.MediaItem)
	for _, m := range items {
		// Group by number + partIndex so cd1 and cd2 never collide
		key := fmt.Sprintf("%s#p%d", strings.ToUpper(m.NumberNorm), m.PartIndex)
		groups[key] = append(groups[key], m)
	}

	plan := &Plan{
		PlanID:    fmt.Sprintf("wp_%d", time.Now().UnixNano()),
		LibraryID: libraryID,
		CreatedAt: time.Now(),
	}

	for _, grp := range groups {
		if len(grp) < 2 {
			continue
		}
		// Pick highest-scoring item as winner
		bestIdx := 0
		bestScore := -1
		for i, m := range grp {
			sc := m.QualityScore
			if sc == 0 {
				sc = organizer.ComputeQualityScore(m.Resolution, m.SubKind, m.IsUncensored, m.FileSize, policy)
			}
			if sc > bestScore {
				bestScore = sc
				bestIdx = i
			}
		}
		winner := grp[bestIdx]
		for i, loser := range grp {
			if i == bestIdx {
				continue
			}
			lMeta, _ := fsutil.StatMeta(loser.VideoPath)
			wMeta, _ := fsutil.StatMeta(winner.VideoPath)
			pi := PlanItem{
				Number: winner.NumberNorm,
				Incoming: CandidateSummary{
					MediaID:       winner.ID,
					Path:          winner.VideoPath,
					Resolution:    winner.Resolution,
					SubKind:       winner.SubKind,
					IsUncensored:  winner.IsUncensored,
					FileSize:      winner.FileSize,
					Score:         bestScore,
					HardlinkCount: wMeta.HardlinkCount,
				},
				Existing: CandidateSummary{
					MediaID:       loser.ID,
					Path:          loser.VideoPath,
					Resolution:    loser.Resolution,
					SubKind:       loser.SubKind,
					IsUncensored:  loser.IsUncensored,
					FileSize:      loser.FileSize,
					Score:         loser.QualityScore,
					HardlinkCount: lMeta.HardlinkCount,
				},
			}
			if matchesWhitelist(loser.VideoPath, whitelist) {
				pi.Action = "protected"
				pi.Reason = "命中洗版白名单"
				plan.Summary.ProtectedCount++
			} else {
				pi.Action = "upgrade"
				pi.Reason = fmt.Sprintf("保留高分版本(%d)，回收低分副本(%d)", bestScore, loser.QualityScore)
				if policy.InheritSubtitles && winner.SubKind == "none" {
					pi.InheritSubtitles = findExternalSubtitles(loser.VideoPath)
				}
				if lMeta.HardlinkCount > 1 {
					pi.Warnings = append(pi.Warnings, fmt.Sprintf("旧文件存在硬链接(nlink=%d)，不影响保种原文件", lMeta.HardlinkCount))
					plan.Summary.HardlinkWarnings++
				}
				plan.Summary.UpgradeCount++
			}
			plan.Items = append(plan.Items, pi)
		}
	}

	s.mu.Lock()
	s.plans[plan.PlanID] = plan
	s.mu.Unlock()
	return plan, nil
}

// ApplyPlan executes a previously generated WashPlan: inherits external subtitles
// and archives losing versions safely into the same-device trash vault.
func (s *Service) ApplyPlan(ctx context.Context, planID string) (int, error) {
	s.mu.Lock()
	plan, ok := s.plans[planID]
	s.mu.Unlock()
	if !ok {
		return 0, errors.New("wash plan not found or expired")
	}

	var lib *db.Library
	if plan.LibraryID > 0 {
		lib, _ = s.store.GetLibrary(plan.LibraryID)
	}
	libRoot := ""
	trashOverride := ""
	if lib != nil {
		libRoot = lib.TargetDir
		trashOverride = lib.WashPolicy.TrashDirOverride
	}

	applied := 0
	for _, it := range plan.Items {
		if it.Action != "upgrade" {
			continue
		}
		if err := s.ExecuteUpgrade(ctx, it, libRoot, trashOverride); err == nil {
			applied++
		}
	}
	return applied, nil
}

// ExecuteUpgrade inherits subtitles from existing to incoming and moves existing to trash.
func (s *Service) ExecuteUpgrade(_ context.Context, it PlanItem, libRoot, trashOverride string) error {
	samePath := strings.EqualFold(fsutil.NormalizePathKey(it.Existing.Path), fsutil.NormalizePathKey(it.Incoming.Path))

	// 1. Inherit external subtitles before trashing old version
	if len(it.InheritSubtitles) > 0 && it.Incoming.Path != "" {
		dstDir := filepath.Dir(it.Incoming.Path)
		dstStem := strings.TrimSuffix(filepath.Base(it.Incoming.Path), filepath.Ext(it.Incoming.Path))
		for _, sub := range it.InheritSubtitles {
			if _, err := os.Stat(sub); err != nil {
				continue
			}
			ext := filepath.Ext(sub)
			dstSub := filepath.Join(dstDir, dstStem+".zh-cn"+ext)
			if !strings.EqualFold(fsutil.NormalizePathKey(sub), fsutil.NormalizePathKey(dstSub)) {
				_ = fsutil.CopyFile(sub, dstSub)
			}
		}
	}

	if samePath {
		// Same-path overwrite was already archived via BeforePlaceVideo; never delete the newly written file or row!
		return nil
	}

	// 2. Archive old video + its NFO to same-device trash vault
	var related []string
	if it.Existing.MediaID > 0 {
		if oldItem, err := s.store.GetMediaByID(it.Existing.MediaID); err == nil {
			if oldItem.NFOPath != "" && filepath.Dir(oldItem.NFOPath) != filepath.Dir(it.Incoming.Path) {
				related = append(related, oldItem.NFOPath)
			}
		}
	}
	if _, err := os.Stat(it.Existing.Path); err == nil {
		if _, err := s.trashSvc.MoveToTrash(it.Existing.MediaID, it.Number, it.Existing.Path, related, libRoot, trashOverride, "wash-upgrade"); err != nil {
			return err
		}
	}
	if it.Existing.MediaID > 0 && it.Existing.MediaID != it.Incoming.MediaID {
		_ = s.store.DeleteMediaItem(it.Existing.MediaID)
	}
	return nil
}

// ArchiveBeforeSamePathReplace safely archives an existing file before an identical target path overwrites it.
func (s *Service) ArchiveBeforeSamePathReplace(it PlanItem, libRoot, trashOverride string) (int64, error) {
	if _, err := os.Stat(it.Existing.Path); err != nil {
		return 0, nil
	}
	ti, err := s.trashSvc.MoveToTrash(it.Existing.MediaID, it.Number, it.Existing.Path, nil, libRoot, trashOverride, "wash-upgrade-same-path")
	if err != nil {
		return 0, err
	}
	return ti.ID, nil
}

// RollbackTrash restores an archived item if the replacement placement failed.
func (s *Service) RollbackTrash(trashID int64) {
	if trashID > 0 {
		_, _ = s.trashSvc.Restore(trashID, "original")
	}
}

// CleanupJunkFiles moves junk/ad files in sourceDir into the trash vault (only when library.CleanupJunk is enabled).
func (s *Service) CleanupJunkFiles(lib *db.Library, dir string, dryRun bool) ([]string, error) {
	if !lib.CleanupJunk {
		return nil, nil
	}
	rt := s.getSettings()
	cleanerCfg := parser.CleanerConfig{
		Words:          rt.CleanerWords,
		Regexes:        rt.CleanerRegexes,
		JunkExtensions: rt.JunkExtensions,
		JunkKeywords:   rt.JunkKeywords,
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var cleaned []string
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		p := filepath.Join(dir, e.Name())
		fi, err := e.Info()
		if err != nil {
			continue
		}
		cls := parser.ClassifyFile(p, fi.Size(), lib.MinVideoSizeMB, cleanerCfg)
		if cls.Kind == "junk" {
			cleaned = append(cleaned, p)
			if !dryRun {
				_, _ = s.trashSvc.MoveToTrash(0, "junk", p, nil, lib.SourceDir, lib.WashPolicy.TrashDirOverride, cls.Reason)
			}
		}
	}
	return cleaned, nil
}

func matchesWhitelist(path string, patterns []string) bool {
	base := filepath.Base(path)
	for _, pat := range patterns {
		pat = strings.TrimSpace(pat)
		if pat == "" {
			continue
		}
		if strings.HasPrefix(pat, "re:") {
			if re, err := regexp.Compile(strings.TrimPrefix(pat, "re:")); err == nil && re.MatchString(path) {
				return true
			}
			continue
		}
		if ok, _ := filepath.Match(strings.ToLower(pat), strings.ToLower(base)); ok {
			return true
		}
		if strings.Contains(strings.ToLower(base), strings.ToLower(pat)) {
			return true
		}
	}
	return false
}

func findExternalSubtitles(videoPath string) []string {
	dir := filepath.Dir(videoPath)
	stem := strings.ToLower(strings.TrimSuffix(filepath.Base(videoPath), filepath.Ext(videoPath)))
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(e.Name()), "."))
		if ext != "srt" && ext != "ass" && ext != "ssa" && ext != "vtt" {
			continue
		}
		if strings.HasPrefix(strings.ToLower(e.Name()), stem) {
			out = append(out, filepath.Join(dir, e.Name()))
		}
	}
	return out
}
