package washer_test

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mtt-project/mtt/internal/config"
	"github.com/mtt-project/mtt/internal/db"
	"github.com/mtt-project/mtt/internal/fsutil"
	"github.com/mtt-project/mtt/internal/metatube"
	"github.com/mtt-project/mtt/internal/organizer"
	"github.com/mtt-project/mtt/internal/scheduler"
	"github.com/mtt-project/mtt/internal/trailer"
	"github.com/mtt-project/mtt/internal/trash"
	"github.com/mtt-project/mtt/internal/washer"
)

func waitTaskDone(t *testing.T, store *db.Store, id int64) *db.Task {
	t.Helper()
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		task, err := store.GetTask(id)
		if err == nil && (task.Status == "success" || task.Status == "skipped" || task.Status == "failed" || task.Status == "cancelled" || task.Status == "translation_failed") {
			return task
		}
		time.Sleep(40 * time.Millisecond)
	}
	task, _ := store.GetTask(id)
	t.Fatalf("timeout waiting for task %d (status=%v)", id, task)
	return nil
}

func TestWashShortCircuitUpgradeSubtitleInheritTrashRestoreAndMultipart(t *testing.T) {
	tmp := t.TempDir()
	store, err := db.Open(filepath.Join(tmp, "mtt.db"), filepath.Join(tmp, "bak"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer store.Close()

	mock := metatube.NewMockServer("tok-wash")
	defer mock.Close()

	rt := config.DefaultRuntimeSettings(config.DefaultBootstrap())
	rt.MetaTubeURL = mock.URL()
	rt.MetaTubeToken = "tok-wash"
	rt.WorkerCount = 2
	rt.TranslateEnabled = false

	rm := metatube.NewResilienceManager(filepath.Join(tmp, "cache"))
	client := metatube.NewClient(rt.MetaTubeURL, rt.MetaTubeToken, "", store, rm)
	trSvc := trailer.NewService(client, "wash-sec", filepath.Join(tmp, "tmp"), rt)
	orgSvc := organizer.NewService(store, client, trSvc, fsutil.NewPathLocker(), filepath.Join(tmp, "tmp"), func() *config.RuntimeSettings { return rt })
	trashSvc := trash.NewService(store, filepath.Join(tmp, "fallback-trash"), func() int { return 30 })
	washSvc := washer.NewService(store, trashSvc, orgSvc, func() *config.RuntimeSettings { return rt })
	bus := scheduler.NewEventBus()
	sched := scheduler.New(store, orgSvc, washSvc, bus, func() *config.RuntimeSettings { return rt })
	sched.Start()
	defer sched.Stop()

	srcDir := filepath.Join(tmp, "in")
	dstDir := filepath.Join(tmp, "lib")
	_ = os.MkdirAll(srcDir, 0o755)
	_ = os.MkdirAll(dstDir, 0o755)

	policy := db.DefaultWashPolicy()
	policy.Enabled = true
	policy.AutoApply = true
	policy.InheritSubtitles = true

	lib, err := store.CreateLibrary(&db.Library{
		Name:           "WashLib",
		SourceDir:      srcDir,
		TargetDir:      dstDir,
		OrganizeMode:   "copy",
		NamingTemplate: "{number}/{number}",
		MinVideoSizeMB: 0,
		TrailerMode:    "off",
		ProviderFilter: "FANZA",
		CleanupJunk:    true,
		WashPolicy:     policy,
	})
	if err != nil {
		t.Fatal(err)
	}

	// 1. Organize initial 1080p version with an external .srt subtitle + junk file in source dir
	v1080 := filepath.Join(srcDir, "SSIS-001-1080p.mp4")
	_ = os.WriteFile(v1080, bytes.Repeat([]byte("A"), 4096), 0o644)
	_ = os.WriteFile(filepath.Join(srcDir, "SSIS-001-1080p.zh-cn.srt"), []byte("1\n00:00:01,000 --> 00:00:03,000\n中文字幕测试\n"), 0o644)
	_ = os.WriteFile(filepath.Join(srcDir, "点击进入澳门赌场.url"), []byte("[InternetShortcut]\n"), 0o644)

	t1, err := sched.EnqueueOrganize(lib.ID, v1080, "", "", false)
	if err != nil {
		t.Fatal(err)
	}
	res1 := waitTaskDone(t, store, t1.ID)
	if res1.Status != "success" {
		t.Fatalf("task1 expected success, got %s (%s)", res1.Status, res1.ErrorMsg)
	}

	// Junk .url file should have been cleaned to trash since CleanupJunk=true
	if _, err := os.Stat(filepath.Join(srcDir, "点击进入澳门赌场.url")); err == nil {
		t.Fatalf("junk file should have been moved to trash when CleanupJunk=true")
	}

	// 2. Incoming lower-priority 720p version -> MUST short-circuit to "skipped" BEFORE scraping!
	v720 := filepath.Join(srcDir, "SSIS-001-720p.mp4")
	_ = os.WriteFile(v720, bytes.Repeat([]byte("B"), 2048), 0o644)
	t2, _ := sched.EnqueueOrganize(lib.ID, v720, "", "", false)
	res2 := waitTaskDone(t, store, t2.ID)
	if res2.Status != "skipped" {
		t.Fatalf("expected lower quality incoming to be skipped, got %s (%s)", res2.Status, res2.ErrorMsg)
	}

	// 3. Incoming higher-priority 4K version (same target filename SSIS-001.mp4!)
	// Must archive old 1080p version to same-device .mtt-trash/, keep new 4K file intact, and preserve external subtitle!
	v4k := filepath.Join(srcDir, "SSIS-001-4K.mp4")
	_ = os.WriteFile(v4k, bytes.Repeat([]byte("4"), 8192), 0o644)
	t3, _ := sched.EnqueueOrganize(lib.ID, v4k, "", "", false)
	res3 := waitTaskDone(t, store, t3.ID)
	if res3.Status != "success" {
		t.Fatalf("task3 4K upgrade expected success, got %s (%s)", res3.Status, res3.ErrorMsg)
	}
	// Verify the file at TargetPath is indeed the NEW 8192-byte 4K file (not accidentally trashed!)
	stNew, err := os.Stat(res3.TargetPath)
	if err != nil || stNew.Size() != 8192 {
		t.Fatalf("expected new 4K file (8192 bytes) at %s, got err=%v st=%v", res3.TargetPath, err, stNew)
	}

	// Verify old 1080p file exists in same-device .mtt-trash/ vault
	trashItems, err := store.ListTrashRecords(false)
	if err != nil {
		t.Fatal(err)
	}
	var washedTrash *db.TrashRecord
	for i := range trashItems {
		if trashItems[i].NumberNorm == "SSIS-001" {
			washedTrash = &trashItems[i]
			break
		}
	}
	if washedTrash == nil {
		t.Fatalf("expected old SSIS-001 in trash vault, got %+v", trashItems)
	}
	if !strings.Contains(filepath.ToSlash(washedTrash.TrashPath), ".mtt-trash") {
		t.Fatalf("expected same-device .mtt-trash vault, got %s", washedTrash.TrashPath)
	}

	// Verify external subtitle was losslessly inherited alongside the new 4K file!
	inheritedSub := filepath.Join(filepath.Dir(res3.TargetPath), "SSIS-001-4K.zh-cn.srt")
	if _, err := os.Stat(inheritedSub); err != nil {
		t.Fatalf("expected inherited external subtitle at %s: %v", inheritedSub, err)
	}

	// Simulate target path collision, then test trash restore in "coexist" mode
	_ = os.WriteFile(washedTrash.OriginalPath, []byte("existing-blocker"), 0o644)
	restoredPath, err := trashSvc.Restore(washedTrash.ID, "coexist")
	if err != nil {
		t.Fatalf("trash restore coexist failed: %v", err)
	}
	if !strings.Contains(restoredPath, ".restored-") {
		t.Fatalf("expected coexist restored filename on collision, got %s", restoredPath)
	}
	if _, err := os.Stat(restoredPath); err != nil {
		t.Fatalf("restored coexist file missing: %v", err)
	}

	// 4. Multipart CD1 / CD2 batch test (pass CD2 first to verify EnqueueBatch orders CD1 first!)
	cd2 := filepath.Join(srcDir, "200GANA-2348-cd2.mp4")
	cd1 := filepath.Join(srcDir, "200GANA-2348-cd1.mp4")
	_ = os.WriteFile(cd2, bytes.Repeat([]byte("2"), 4096), 0o644)
	_ = os.WriteFile(cd1, bytes.Repeat([]byte("1"), 4096), 0o644)
	lib2, _ := store.CreateLibrary(&db.Library{
		Name:           "MultiLib",
		SourceDir:      srcDir,
		TargetDir:      filepath.Join(tmp, "lib2"),
		OrganizeMode:   "copy",
		NamingTemplate: "{number}/{number}",
		MinVideoSizeMB: 0,
		TrailerMode:    "off",
		WashPolicy:     policy,
	})
	tasks, err := sched.EnqueueBatch(lib2.ID, []string{cd2, cd1}, false)
	if err != nil || len(tasks) != 2 {
		t.Fatalf("EnqueueBatch failed: %v", err)
	}
	if !strings.Contains(tasks[0].SourcePath, "cd1") {
		t.Fatalf("expected CD1 enqueued first, got %s", tasks[0].SourcePath)
	}
	rCD1 := waitTaskDone(t, store, tasks[0].ID)
	rCD2 := waitTaskDone(t, store, tasks[1].ID)
	if rCD1.Status != "success" || rCD2.Status != "success" {
		t.Fatalf("multipart CD1/CD2 failed: cd1=%s(%s) cd2=%s(%s)", rCD1.Status, rCD1.ErrorMsg, rCD2.Status, rCD2.ErrorMsg)
	}
	if filepath.Dir(rCD1.TargetPath) != filepath.Dir(rCD2.TargetPath) {
		t.Fatalf("CD1 and CD2 must land in exact same folder! cd1=%s cd2=%s", rCD1.TargetPath, rCD2.TargetPath)
	}
}
