package trash

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/mtt-project/mtt/internal/db"
	"github.com/mtt-project/mtt/internal/fsutil"
)

type Manifest struct {
	NumberNorm    string    `json:"number_norm"`
	OriginalPath  string    `json:"original_path"`
	RelatedFiles  []string  `json:"related_files"`
	HardlinkCount uint64    `json:"hardlink_count"`
	Reason        string    `json:"reason"`
	CreatedAt     time.Time `json:"created_at"`
	ExpireAt      time.Time `json:"expire_at"`
}

type Service struct {
	store         *db.Store
	defaultRoot   string
	retentionDays func() int
}

func NewService(store *db.Store, defaultRoot string, retentionDays func() int) *Service {
	return &Service{
		store:         store,
		defaultRoot:   defaultRoot,
		retentionDays: retentionDays,
	}
}

// ResolveTrashBase selects a same-device .mtt-trash directory to guarantee
// zero-copy atomic rename on local drives and mounted network disks.
func (s *Service) ResolveTrashBase(filePath, libraryRoot, overrideDir string) string {
	candidates := []string{}
	if strings.TrimSpace(overrideDir) != "" {
		candidates = append(candidates, overrideDir)
	}
	if strings.TrimSpace(libraryRoot) != "" {
		candidates = append(candidates, filepath.Join(libraryRoot, ".mtt-trash"))
	}
	if s.defaultRoot != "" {
		candidates = append(candidates, filepath.Join(s.defaultRoot, ".mtt-trash"))
	}
	for _, cand := range candidates {
		if same, err := fsutil.SameDevice(filePath, cand); err == nil && same {
			return cand
		}
	}
	// Fallback to sibling .mtt-trash in the file's parent mount.
	return filepath.Join(filepath.Dir(filepath.Dir(filePath)), ".mtt-trash")
}

// MoveToTrash archives primaryFile and optional relatedFiles into a timestamped
// trash folder on the same mount, recording hardlink count and restore metadata.
func (s *Service) MoveToTrash(mediaID int64, numberNorm, primaryFile string, relatedFiles []string, libraryRoot, overrideDir, reason string) (*db.TrashRecord, error) {
	primaryFile = fsutil.NormalizeNFC(primaryFile)
	meta, err := fsutil.StatMeta(primaryFile)
	if err != nil {
		return nil, fmt.Errorf("stat before trash: %w", err)
	}

	days := 30
	if s.retentionDays != nil && s.retentionDays() > 0 {
		days = s.retentionDays()
	}
	now := time.Now()
	expireAt := now.Add(time.Duration(days) * 24 * time.Hour)

	base := s.ResolveTrashBase(primaryFile, libraryRoot, overrideDir)
	slot := filepath.Join(base, fmt.Sprintf("%s_%d", sanitizeSlot(numberNorm), now.UnixNano()))
	if err := os.MkdirAll(slot, 0o755); err != nil {
		return nil, err
	}

	dstPrimary := filepath.Join(slot, filepath.Base(primaryFile))
	if err := fsutil.MoveFile(primaryFile, dstPrimary); err != nil {
		return nil, fmt.Errorf("move primary to trash: %w", err)
	}

	var movedRelated []map[string]string
	for _, rf := range relatedFiles {
		rf = fsutil.NormalizeNFC(rf)
		if rf == "" || strings.EqualFold(rf, primaryFile) {
			continue
		}
		if _, err := os.Stat(rf); err != nil {
			continue
		}
		dstRel := filepath.Join(slot, filepath.Base(rf))
		if err := fsutil.MoveFile(rf, dstRel); err == nil {
			movedRelated = append(movedRelated, map[string]string{"orig": rf, "trash": dstRel})
		}
	}

	manifest := Manifest{
		NumberNorm:    numberNorm,
		OriginalPath:  primaryFile,
		RelatedFiles:  relatedFiles,
		HardlinkCount: meta.HardlinkCount,
		Reason:        reason,
		CreatedAt:     now,
		ExpireAt:      expireAt,
	}
	mb, _ := json.MarshalIndent(manifest, "", "  ")
	_ = os.WriteFile(filepath.Join(slot, "manifest.json"), mb, 0o644)

	relJSON, _ := json.Marshal(movedRelated)
	rec, err := s.store.CreateTrashRecord(&db.TrashRecord{
		MediaItemID:   mediaID,
		NumberNorm:    numberNorm,
		OriginalPath:  primaryFile,
		TrashPath:     dstPrimary,
		RelatedJSON:   string(relJSON),
		HardlinkCount: int64(meta.HardlinkCount),
		Reason:        reason,
		ExpireAt:      expireAt,
	})
	if err != nil {
		return nil, err
	}

	// Clean empty directory left behind safely (stopping at libraryRoot).
	if libraryRoot != "" {
		fsutil.SafeRemoveEmptyParents(filepath.Dir(primaryFile), libraryRoot)
	}
	return rec, nil
}

// Restore moves a trashed item back to original path ("original") or alongside
// any existing file ("coexist").
func (s *Service) Restore(id int64, mode string) (string, error) {
	rec, err := s.store.GetTrashRecord(id)
	if err != nil {
		return "", err
	}
	if rec.Restored {
		return rec.OriginalPath, nil
	}
	if _, err := os.Stat(rec.TrashPath); err != nil {
		return "", fmt.Errorf("trashed file no longer exists: %w", err)
	}

	dst := rec.OriginalPath
	if _, err := os.Stat(dst); err == nil {
		if mode != "coexist" {
			return "", fmt.Errorf("destination %q already exists; use mode=coexist to restore alongside", dst)
		}
		ext := filepath.Ext(dst)
		base := strings.TrimSuffix(dst, ext)
		dst = fmt.Sprintf("%s.restored-%d%s", base, time.Now().Unix(), ext)
	}

	if err := fsutil.MoveFile(rec.TrashPath, dst); err != nil {
		return "", err
	}

	var rels []map[string]string
	_ = json.Unmarshal([]byte(rec.RelatedJSON), &rels)
	for _, rm := range rels {
		orig := rm["orig"]
		tr := rm["trash"]
		if orig == "" || tr == "" {
			continue
		}
		if _, err := os.Stat(tr); err == nil {
			if _, existErr := os.Stat(orig); os.IsNotExist(existErr) {
				_ = fsutil.MoveFile(tr, orig)
			}
		}
	}

	_ = os.RemoveAll(filepath.Dir(rec.TrashPath))
	if err := s.store.MarkTrashRestored(id); err != nil {
		return dst, err
	}
	return dst, nil
}

// DeletePermanent physically deletes one trash record.
func (s *Service) DeletePermanent(id int64) error {
	rec, err := s.store.GetTrashRecord(id)
	if err != nil {
		return err
	}
	slotDir := filepath.Dir(rec.TrashPath)
	if strings.Contains(slotDir, ".mtt-trash") {
		_ = os.RemoveAll(slotDir)
	} else {
		_ = os.Remove(rec.TrashPath)
	}
	return s.store.DeleteTrashRecord(id)
}

// PurgeExpired removes all expired trash items; if forceAll is true, clears everything.
func (s *Service) Purge(forceAll bool) (int, error) {
	records, err := s.store.ListTrashRecords(false)
	if err != nil {
		return 0, err
	}
	now := time.Now()
	purged := 0
	for _, r := range records {
		if forceAll || now.After(r.ExpireAt) {
			if err := s.DeletePermanent(r.ID); err == nil {
				purged++
			}
		}
	}
	return purged, nil
}

func sanitizeSlot(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return "item"
	}
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		}
	}
	if b.Len() == 0 {
		return "item"
	}
	return b.String()
}
