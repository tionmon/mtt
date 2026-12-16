package subtitle

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/transform"

	"github.com/mtt-project/mtt/internal/config"
	"github.com/mtt-project/mtt/internal/db"
	"github.com/mtt-project/mtt/internal/fsutil"
	"github.com/mtt-project/mtt/internal/organizer"
)

func TestSubtitleEncodingValidationAndLocalApply(t *testing.T) {
	// 1. GBK -> clean UTF-8 conversion
	gbkBytes, _, err := transform.Bytes(simplifiedchinese.GB18030.NewEncoder(), []byte("1\n00:00:01,000 --> 00:00:03,000\n这是简体中文字幕测试内容\n"))
	if err != nil {
		t.Fatal(err)
	}
	clean, err := NormalizeAndValidateSubtitle(gbkBytes)
	if err != nil {
		t.Fatalf("GB18030 subtitle should convert cleanly: %v", err)
	}
	if !strings.Contains(string(clean), "这是简体中文字幕测试内容") {
		t.Fatalf("unexpected decoded UTF-8 content: %q", string(clean))
	}

	// 2. Pure English subtitle rejected (no Chinese dialogue)
	if _, err := NormalizeAndValidateSubtitle([]byte("1\n00:00:01,000 --> 00:00:03,000\nHello English world only\n")); err == nil {
		t.Fatalf("expected non-Chinese subtitle to be rejected")
	}

	// 3. Binary/garbled payload rejected
	if _, err := NormalizeAndValidateSubtitle([]byte{0x00, 0x01, 0x02, 0x03, 0xFF, 0xFE, 0x00, 0x01, 0x00, 0x02, 0x00, 0x03, 0x00, 0x04, 0x00, 0x05, 0x00, 0x06}); err == nil {
		t.Fatalf("expected binary garbage to be rejected")
	}

	// 4. Local index sync + CD2 part matching + Apply updates NFO & DB
	tmp := t.TempDir()
	store, err := db.Open(filepath.Join(tmp, "mtt.db"), filepath.Join(tmp, "bak"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	subDir := filepath.Join(tmp, "subs")
	_ = os.MkdirAll(subDir, 0o755)
	_ = os.WriteFile(filepath.Join(subDir, "SSIS-001-cd1.srt"), gbkBytes, 0o644)
	_ = os.WriteFile(filepath.Join(subDir, "SSIS-001-cd2.ass"), []byte("\uFEFF[Script Info]\nDialogue: 0,0:00:01.00,0:00:04.00,Default,,0,0,0,,第二段中文字幕对话\n"), 0o644)

	rt := config.DefaultRuntimeSettings(config.DefaultBootstrap())
	rt.SubtitleLocalDirs = []string{subDir}
	rt.SubtitleXunleiEnabled = false

	svc := NewService(store, fsutil.NewPathLocker(), nil, filepath.Join(tmp, "tmp"), func() *config.RuntimeSettings { return rt })
	stats, err := svc.SyncAllIndexes(context.Background())
	if err != nil || stats.LocalIndexed != 2 {
		t.Fatalf("SyncAllIndexes failed: stats=%+v err=%v", stats, err)
	}

	cands, err := svc.Search(context.Background(), "SSIS-001", 2, false)
	if err != nil || len(cands) != 2 {
		t.Fatalf("Search failed: cands=%+v err=%v", cands, err)
	}
	if cands[0].PartIndex != 2 {
		t.Fatalf("expected CD2 subtitle ranked first for partIndex=2, got %+v", cands)
	}

	// Create dummy media item & NFO and apply CD2 subtitle
	vidDir := filepath.Join(tmp, "video")
	_ = os.MkdirAll(vidDir, 0o755)
	vidPath := filepath.Join(vidDir, "SSIS-001-cd2.mp4")
	nfoPath := filepath.Join(vidDir, "SSIS-001-cd2.nfo")
	_ = os.WriteFile(vidPath, []byte("vid"), 0o644)
	_ = organizer.WriteNFOAtomic(fsutil.NewPathLocker(), nfoPath, &organizer.MovieNFO{Title: "SSIS-001", Num: "SSIS-001"}, filepath.Join(tmp, "tmp"))

	item, err := store.UpsertMediaItem(&db.MediaItem{
		NumberNorm: "SSIS-001",
		VideoPath:  vidPath,
		NFOPath:    nfoPath,
		PartIndex:  2,
		SubKind:    "none",
	})
	if err != nil {
		t.Fatal(err)
	}

	dstSub, err := svc.Apply(context.Background(), item.ID, cands[0], false)
	if err != nil {
		t.Fatalf("Apply subtitle failed: %v", err)
	}
	if !strings.HasSuffix(dstSub, "SSIS-001-cd2.zh-cn.ass") {
		t.Fatalf("unexpected dstSub: %s", dstSub)
	}
	nfoAfter, err := organizer.ReadNFO(nfoPath)
	if err != nil {
		t.Fatal(err)
	}
	foundTag := false
	for _, tg := range nfoAfter.Tags {
		if tg == "中文字幕" {
			foundTag = true
		}
	}
	if !foundTag {
		t.Fatalf("expected 中文字幕 tag appended to NFO, got %+v", nfoAfter.Tags)
	}
}
