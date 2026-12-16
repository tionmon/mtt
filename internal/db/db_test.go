package db

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/mtt-project/mtt/internal/config"
)

func TestStoreWALBackupAndEmptyGuard(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "mtt.db")
	backupDir := filepath.Join(dir, "backups")

	s, err := Open(dbPath, backupDir)
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer s.Close()

	// Settings default + persistence
	bs := config.DefaultBootstrap()
	bs.DataDir = dir
	bs.MetaTubeURL = "http://192.168.1.164:18080"
	rt, err := s.LoadRuntimeSettings(bs)
	if err != nil || rt.MetaTubeURL != bs.MetaTubeURL {
		t.Fatalf("LoadRuntimeSettings unexpected: %+v err=%v", rt, err)
	}
	rt.WorkerCount = 5
	if err := s.SaveRuntimeSettings(rt); err != nil {
		t.Fatalf("SaveRuntimeSettings: %v", err)
	}
	// Reload with different bootstrap URL should NOT overwrite saved runtime settings
	bs2 := config.DefaultBootstrap()
	bs2.MetaTubeURL = "http://other:8080"
	rt2, err := s.LoadRuntimeSettings(bs2)
	if err != nil || rt2.MetaTubeURL != "http://192.168.1.164:18080" || rt2.WorkerCount != 5 {
		t.Fatalf("Runtime settings overwritten unexpectedly: %+v", rt2)
	}

	// Upsert media item + empty overwrite guard
	item, err := s.UpsertMediaItem(&MediaItem{
		NumberNorm: "SSIS-001",
		Title:      "Valid Title",
		Actors:     []string{"葵つかさ"},
		VideoPath:  filepath.Join(dir, "SSIS-001.mp4"),
	})
	if err != nil || item.ID == 0 {
		t.Fatalf("UpsertMediaItem: %v", err)
	}
	// Try overwriting with empty title/actors
	item2, err := s.UpsertMediaItem(&MediaItem{
		NumberNorm: "SSIS-001",
		Title:      "",
		Actors:     nil,
		VideoPath:  filepath.Join(dir, "SSIS-001.mp4"),
	})
	if err != nil {
		t.Fatalf("UpsertMediaItem 2: %v", err)
	}
	if item2.Title != "Valid Title" || len(item2.Actors) != 1 {
		t.Fatalf("empty overwrite guard failed: title=%q actors=%v", item2.Title, item2.Actors)
	}

	// Translation cache
	k := TranslationCacheKey("openai", "ja", "zh-CN", "テスト")
	if err := s.SetTranslationCache(k, "openai", "ja", "zh-CN", "テスト", "测试"); err != nil {
		t.Fatalf("SetTranslationCache: %v", err)
	}
	if got, ok := s.GetTranslationCache(k); !ok || got != "测试" {
		t.Fatalf("GetTranslationCache got=%q ok=%v", got, ok)
	}

	// VACUUM INTO backup
	bak, err := s.BackupTo(context.Background(), "")
	if err != nil {
		t.Fatalf("BackupTo: %v", err)
	}
	if st, err := os.Stat(bak); err != nil || st.Size() == 0 {
		t.Fatalf("backup file invalid: %v", err)
	}

	// Downgrade guard
	if _, err := s.writeDB.Exec(`INSERT INTO schema_migrations(version, name) VALUES(999, 'future')`); err != nil {
		t.Fatalf("insert future version: %v", err)
	}
	_ = s.Close()

	if _, err := Open(dbPath, backupDir); err == nil {
		t.Fatalf("expected downgrade guard error for schema version 999")
	}
}
