package audit

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/mtt-project/mtt/internal/db"
	"github.com/mtt-project/mtt/internal/fsutil"
	"github.com/mtt-project/mtt/internal/organizer"
	"github.com/mtt-project/mtt/internal/trash"
)

type ScanSummary struct {
	TotalIssues int            `json:"total_issues"`
	ByType      map[string]int `json:"by_type"`
}

type Service struct {
	store    *db.Store
	orgSvc   *organizer.Service
	trashSvc *trash.Service
}

func NewService(store *db.Store, orgSvc *organizer.Service, trashSvc *trash.Service) *Service {
	return &Service{store: store, orgSvc: orgSvc, trashSvc: trashSvc}
}

// RunScan performs a comprehensive, read-only health audit across media items, STRM targets,
// NFD filenames, missing artwork/NFO/stills/trailers, duplicate numbers, and SQLite integrity.
func (s *Service) RunScan(ctx context.Context) (*ScanSummary, error) {
	summary := &ScanSummary{ByType: map[string]int{}}
	var found []db.AuditIssue
	record := func(mediaID int64, issueType, severity, targetPath string, detail map[string]any) {
		b, _ := json.Marshal(detail)
		found = append(found, db.AuditIssue{
			MediaItemID: mediaID,
			IssueType:   issueType,
			Severity:    severity,
			TargetPath:  targetPath,
			DetailJSON:  string(b),
			Status:      "open",
		})
		summary.TotalIssues++
		summary.ByType[issueType]++
	}

	// 1. SQLite integrity check
	var integrity string
	if err := s.store.ReadDB().QueryRow(`PRAGMA integrity_check`).Scan(&integrity); err != nil || !strings.EqualFold(integrity, "ok") {
		record(0, "db_health", "error", "mtt.db", map[string]any{"integrity": integrity, "error": fmt.Sprint(err)})
	}

	// 2. Scan all indexed media items (paginated so libraries > 200 items are fully audited)
	var items []db.MediaItem
	for page := 1; ; page++ {
		batch, total, err := s.store.ListMediaItems(db.MediaFilter{Page: page, PageSize: 200})
		if err != nil {
			return nil, err
		}
		items = append(items, batch...)
		if len(batch) == 0 || len(items) >= total {
			break
		}
	}

	byNumPart := make(map[string][]db.MediaItem)
	for _, m := range items {
		if ctx.Err() != nil {
			break
		}
		key := fmt.Sprintf("%s#p%d", strings.ToUpper(m.NumberNorm), m.PartIndex)
		byNumPart[key] = append(byNumPart[key], m)

		// Missing video / broken STRM
		if m.VideoPath != "" {
			if st, err := os.Stat(m.VideoPath); err != nil {
				record(m.ID, "orphan_files", "warning", m.VideoPath, map[string]any{"reason": "indexed video file missing on disk"})
			} else if strings.EqualFold(filepath.Ext(m.VideoPath), ".strm") {
				raw, _ := os.ReadFile(m.VideoPath)
				target := strings.TrimSpace(string(raw))
				if target == "" || st.Size() == 0 {
					record(m.ID, "broken_strm", "error", m.VideoPath, map[string]any{"reason": "empty .strm file"})
				} else if !isRemoteSTRMTarget(target) && !isUnmountedExternalSTRMTarget(target) {
					if _, err := os.Stat(target); err != nil {
						record(m.ID, "broken_strm", "warning", m.VideoPath, map[string]any{"reason": "local .strm target missing", "target": target})
					}
				}
			}
			// Unicode NFD check
			if m.VideoPath != fsutil.NormalizeNFC(m.VideoPath) {
				record(m.ID, "unicode_nfd", "info", m.VideoPath, map[string]any{"reason": "path contains NFD decomposed Unicode characters"})
			}
		}

		// Missing artwork / NFO / stills / trailer
		var missing []string
		if m.NFOPath == "" {
			missing = append(missing, "nfo")
		} else if _, err := os.Stat(m.NFOPath); err != nil {
			missing = append(missing, "nfo")
		}
		if m.PosterPath == "" {
			missing = append(missing, "poster")
		} else if _, err := os.Stat(m.PosterPath); err != nil {
			missing = append(missing, "poster")
		}
		if m.FanartPath == "" {
			missing = append(missing, "fanart")
		} else if _, err := os.Stat(m.FanartPath); err != nil {
			missing = append(missing, "fanart")
		}
		if m.StillCount == 0 {
			missing = append(missing, "stills")
		}
		if !m.HasTrailer {
			missing = append(missing, "trailer")
		}
		if len(missing) > 0 {
			record(m.ID, "missing_assets", "info", m.VideoPath, map[string]any{"missing": missing, "number": m.NumberNorm})
		}
	}

	// 3. Duplicate normalized numbers (excluding distinct multipart CD1/CD2)
	for _, grp := range byNumPart {
		if len(grp) > 1 {
			var paths []string
			for _, g := range grp {
				paths = append(paths, g.VideoPath)
			}
			record(grp[0].ID, "duplicate_number", "warning", grp[0].VideoPath, map[string]any{
				"number": grp[0].NumberNorm,
				"count":  len(grp),
				"paths":  paths,
			})
		}
	}

	if err := s.store.ReplaceOpenAuditIssues(found); err != nil {
		return nil, err
	}
	return summary, nil
}

// FixIssue safely repairs supported issue types (missing_assets, unicode_nfd, broken_strm, orphan_files).
func (s *Service) FixIssue(ctx context.Context, issueID int64) error {
	issues, err := s.store.ListAuditIssues("open")
	if err != nil {
		return err
	}
	var target *db.AuditIssue
	for i := range issues {
		if issues[i].ID == issueID {
			target = &issues[i]
			break
		}
	}
	if target == nil {
		return errors.New("open audit issue not found")
	}

	switch target.IssueType {
	case "missing_assets":
		if target.MediaItemID <= 0 || s.orgSvc == nil {
			return errors.New("missing media item reference")
		}
		var detail struct {
			Missing []string `json:"missing"`
		}
		_ = json.Unmarshal([]byte(target.DetailJSON), &detail)
		if _, err := s.orgSvc.BackfillAssets(ctx, target.MediaItemID, detail.Missing, false); err != nil {
			return err
		}

	case "unicode_nfd":
		nfc := fsutil.NormalizeNFC(target.TargetPath)
		if nfc != target.TargetPath {
			if err := fsutil.SafeRename(target.TargetPath, nfc); err != nil {
				return err
			}
		}

	case "broken_strm":
		if _, err := os.Stat(target.TargetPath); err == nil && s.trashSvc != nil {
			if _, err := s.trashSvc.MoveToTrash(target.MediaItemID, "broken-strm", target.TargetPath, nil, filepath.Dir(target.TargetPath), "", "audit-broken-strm"); err != nil {
				return err
			}
		}
		if target.MediaItemID > 0 {
			_ = s.store.DeleteMediaItem(target.MediaItemID)
		}

	case "orphan_files":
		if target.MediaItemID > 0 {
			_ = s.store.DeleteMediaItem(target.MediaItemID)
		}

	default:
		return fmt.Errorf("issue type %q requires manual review (e.g. Wash Plan)", target.IssueType)
	}

	return s.store.UpdateAuditIssueStatus(target.ID, "fixed")
}

func isRemoteSTRMTarget(target string) bool {
	lower := strings.ToLower(strings.TrimSpace(target))
	for _, scheme := range []string{"http://", "https://", "rtmp://", "rtsp://", "smb://", "nfs://", "dav://", "davs://", "ftp://"} {
		if strings.HasPrefix(lower, scheme) {
			return true
		}
	}
	return false
}

// isUnmountedExternalSTRMTarget returns true when a local path inside a .strm points to a
// host/Emby mount root (such as /volume1/CloudNAS/...) that is intentionally not mounted
// inside the mtt container, avoiding false-positive broken_strm warnings.
func isUnmountedExternalSTRMTarget(target string) bool {
	t := strings.TrimSpace(target)
	if t == "" {
		return false
	}
	// Unix-style absolute path (e.g. /volume1/CloudNAS/CloudDrive/...)
	if strings.HasPrefix(t, "/") {
		parts := strings.Split(strings.TrimPrefix(filepath.ToSlash(filepath.Clean(t)), "/"), "/")
		if len(parts) == 0 || parts[0] == "" {
			return false
		}
		var mountRoot string
		if len(parts) >= 3 {
			mountRoot = "/" + parts[0] + "/" + parts[1]
		} else {
			mountRoot = "/" + parts[0]
		}
		if _, err := os.Stat(mountRoot); os.IsNotExist(err) {
			return true
		}
		return false
	}
	// Windows drive-letter path (e.g. Z:\CloudNAS\...)
	if vol := filepath.VolumeName(t); vol != "" {
		if _, err := os.Stat(vol + string(os.PathSeparator)); os.IsNotExist(err) {
			return true
		}
	}
	return false
}
