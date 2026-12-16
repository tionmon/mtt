package audit

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/mtt-project/mtt/internal/db"
	"github.com/mtt-project/mtt/internal/stats"
	"github.com/mtt-project/mtt/internal/trash"
)

func TestAuditScanFixAndStats(t *testing.T) {
	tmp := t.TempDir()
	store, err := db.Open(filepath.Join(tmp, "mtt.db"), filepath.Join(tmp, "bak"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	// Create a broken empty .strm file
	strmPath := filepath.Join(tmp, "SSIS-999.strm")
	_ = os.WriteFile(strmPath, []byte(""), 0o644)

	_, err = store.UpsertMediaItem(&db.MediaItem{
		NumberNorm: "SSIS-999",
		Provider:   "FANZA",
		ProviderID: "ssis00999",
		Actors:     []string{"葵つかさ"},
		Maker:      "S1",
		VideoPath:  strmPath,
		Resolution: "4K",
		SubKind:    "embedded",
		FileSize:   1024 * 1024,
		StillCount: 0,
		HasTrailer: false,
	})
	if err != nil {
		t.Fatal(err)
	}

	trashSvc := trash.NewService(store, filepath.Join(tmp, "trash"), func() int { return 30 })
	audSvc := NewService(store, nil, trashSvc)
	sum, err := audSvc.RunScan(context.Background())
	if err != nil {
		t.Fatalf("RunScan failed: %v", err)
	}
	if sum.ByType["broken_strm"] != 1 || sum.ByType["missing_assets"] != 1 {
		t.Fatalf("unexpected audit summary: %+v", sum)
	}

	issues, _ := store.ListAuditIssues("open")
	for _, is := range issues {
		if is.IssueType == "broken_strm" {
			if err := audSvc.FixIssue(context.Background(), is.ID); err != nil {
				t.Fatalf("FixIssue broken_strm failed: %v", err)
			}
		}
	}
	if _, err := os.Stat(strmPath); err == nil {
		t.Fatalf("broken_strm should have been moved to trash")
	}

	ov, err := stats.Compute(store)
	if err != nil {
		t.Fatalf("stats.Compute failed: %v", err)
	}
	if len(ov.Trend30d) != 30 {
		t.Fatalf("expected 30 days in trend, got %d", len(ov.Trend30d))
	}
}
