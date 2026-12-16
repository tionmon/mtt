package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/mtt-project/mtt/internal/audit"
	"github.com/mtt-project/mtt/internal/config"
	"github.com/mtt-project/mtt/internal/crop"
	"github.com/mtt-project/mtt/internal/db"
	"github.com/mtt-project/mtt/internal/fsutil"
	mediaserver "github.com/mtt-project/mtt/internal/integration/media_server"
	"github.com/mtt-project/mtt/internal/integration/notify"
	"github.com/mtt-project/mtt/internal/integration/qbittorrent"
	"github.com/mtt-project/mtt/internal/metatube"
	"github.com/mtt-project/mtt/internal/organizer"
	"github.com/mtt-project/mtt/internal/preview"
	"github.com/mtt-project/mtt/internal/scheduler"
	"github.com/mtt-project/mtt/internal/subtitle"
	"github.com/mtt-project/mtt/internal/trailer"
	"github.com/mtt-project/mtt/internal/trash"
	"github.com/mtt-project/mtt/internal/washer"
	"github.com/mtt-project/mtt/internal/watcher"
)

func TestSYMEDIAEmbyRelayThreeStepFlow(t *testing.T) {
	tmp := t.TempDir()
	srcDir := filepath.Join(tmp, "imtt-raw")
	dstDir := filepath.Join(tmp, "imtt-organized")
	movieDir := filepath.Join(srcDir, "SSIS-001")
	trailerDir := filepath.Join(movieDir, "trailers")
	_ = os.MkdirAll(trailerDir, 0o755)
	_ = os.MkdirAll(dstDir, 0o755)

	// Drop a real .strm + a sidecar trailer .strm (trailer MUST be ignored by scanner!)
	strmPath := filepath.Join(movieDir, "[hhd800.com]@SSIS-001.strm")
	_ = os.WriteFile(strmPath, []byte("http://127.0.0.1:19798/static/0011/SSIS-001.mp4\n"), 0o644)
	_ = os.WriteFile(filepath.Join(trailerDir, "SSIS-001-Trailer.strm"), []byte("http://mtt:9300/trailer\n"), 0o644)

	boot := config.DefaultBootstrap()
	boot.DataDir = tmp
	boot.APIKey = "mtt_relay_test_key"

	store, err := db.Open(filepath.Join(tmp, "mtt.db"), filepath.Join(tmp, "bak"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	lib, err := store.CreateLibrary(&db.Library{
		Name:               "ss-strm",
		SourceDir:          srcDir,
		TargetDir:          dstDir,
		OrganizeMode:       "strm",
		WatchMode:          "off",
		NamingTemplate:     "{letter}/{number}/{number}",
		TrailerMode:        "dynamic_strm",
		WriteEmbyBackdrops: true,
		Enabled:            true,
	})
	if err != nil {
		t.Fatal(err)
	}

	mock := metatube.NewMockServer("mt-relay-tok")
	defer mock.Close()

	rt := config.DefaultRuntimeSettings(boot)
	rt.MetaTubeURL = mock.URL()
	rt.MetaTubeToken = "mt-relay-tok"
	rt.PublicBaseURL = "http://mtt.lan:9300"
	var mu sync.RWMutex
	getRT := func() *config.RuntimeSettings { mu.RLock(); defer mu.RUnlock(); return rt }

	rm := metatube.NewResilienceManager(filepath.Join(tmp, "cache"))
	mt := metatube.NewClient(rt.MetaTubeURL, rt.MetaTubeToken, "", store, rm)
	tr := trailer.NewService(mt, "relay-hmac-secret", filepath.Join(tmp, "tmp"), rt)
	locker := fsutil.NewPathLocker()
	org := organizer.NewService(store, mt, tr, locker, filepath.Join(tmp, "tmp"), getRT)
	trsh := trash.NewService(store, filepath.Join(tmp, "trash"), func() int { return 30 })
	wsh := washer.NewService(store, trsh, org, getRT)
	bus := scheduler.NewEventBus()
	sched := scheduler.New(store, org, wsh, bus, getRT)
	wtch := watcher.NewService(store, sched, getRT)
	crp := crop.NewService(store, mt, locker, filepath.Join(tmp, "tmp"), getRT)
	sub := subtitle.NewService(store, locker, crp, filepath.Join(tmp, "tmp"), getRT)
	prv := preview.NewService(getRT)
	ms := mediaserver.NewService(mt, getRT, nil)
	qb := qbittorrent.NewService(getRT, nil, nil)
	ntf := notify.NewDispatcher(getRT, nil)
	aud := audit.NewService(store, org, trsh)
	authMgr, _ := NewAuthManager(store, boot, "relay-hmac-secret")

	srv := New(Deps{
		Bootstrap: boot, Store: store, Auth: authMgr, MetaTube: mt, Resilience: rm,
		Trailers: tr, Organizer: org, Trash: trsh, Washer: wsh, Scheduler: sched,
		EventBus: bus, Watcher: wtch, Crop: crp, Subtitle: sub, Preview: prv,
		QB: qb, MediaServer: ms, Notify: ntf, Audit: aud,
		SettingsMu: &mu, Settings: &rt, SaveRuntime: func(*config.RuntimeSettings) error { return nil },
	})
	h := srv.Handler()

	// Step 1: SYMEDIA calls GET /emby/Library/SelectableMediaFolders
	r1 := httptest.NewRequest(http.MethodGet, "/emby/Library/SelectableMediaFolders", nil)
	r1.RemoteAddr = "127.0.0.1:41234"
	rec1 := httptest.NewRecorder()
	h.ServeHTTP(rec1, r1)
	if rec1.Code != http.StatusOK {
		t.Fatalf("SelectableMediaFolders failed: %d %s", rec1.Code, rec1.Body.String())
	}
	var folders []struct {
		Name       string `json:"Name"`
		ID         string `json:"Id"`
		SubFolders []struct {
			ID   string `json:"Id"`
			Path string `json:"Path"`
		} `json:"SubFolders"`
	}
	if err := json.Unmarshal(rec1.Body.Bytes(), &folders); err != nil || len(folders) != 1 {
		t.Fatalf("unexpected SelectableMediaFolders: %s", rec1.Body.String())
	}
	if folders[0].Name != lib.Name || len(folders[0].SubFolders) != 1 {
		t.Fatalf("unexpected folder entry: %+v", folders[0])
	}

	// Step 2: SYMEDIA calls GET /emby/Items?ParentId=<libId>&Recursive=True&IncludeItemTypes=Folder,Series&Fields=Path
	r2 := httptest.NewRequest(http.MethodGet, "/emby/Items?ParentId="+folders[0].ID+"&Recursive=True&IncludeItemTypes=Folder%2CSeries&Fields=Path", nil)
	r2.RemoteAddr = "127.0.0.1:41234"
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, r2)
	if rec2.Code != http.StatusOK {
		t.Fatalf("Items failed: %d %s", rec2.Code, rec2.Body.String())
	}
	var itemsResp struct {
		Items []struct {
			Name string `json:"Name"`
			ID   string `json:"Id"`
			Path string `json:"Path"`
		} `json:"Items"`
	}
	_ = json.Unmarshal(rec2.Body.Bytes(), &itemsResp)
	if len(itemsResp.Items) != 1 || itemsResp.Items[0].Name != "SSIS-001" {
		t.Fatalf("expected only SSIS-001 folder (trailers skipped), got %+v", itemsResp.Items)
	}

	// Step 3: SYMEDIA calls POST /emby/Items/{folderId}/Refresh?Recursive=true
	r3 := httptest.NewRequest(http.MethodPost, "/emby/Items/"+itemsResp.Items[0].ID+"/Refresh?Recursive=true", nil)
	r3.RemoteAddr = "127.0.0.1:41234"
	rec3 := httptest.NewRecorder()
	h.ServeHTTP(rec3, r3)
	if rec3.Code != http.StatusNoContent {
		t.Fatalf("Item Refresh expected 204, got %d %s", rec3.Code, rec3.Body.String())
	}

	tasks, _, _ := store.ListTasks(db.TaskFilter{Page: 1, PageSize: 20})
	if len(tasks) != 1 || !strings.HasSuffix(tasks[0].SourcePath, "[hhd800.com]@SSIS-001.strm") {
		t.Fatalf("expected exactly 1 task for main .strm (ignoring trailer .strm), got %+v", tasks)
	}

	// Step 4: Repeat refresh on same folder MUST be idempotent (0 duplicate tasks!)
	r4 := httptest.NewRequest(http.MethodPost, "/emby/Items/"+itemsResp.Items[0].ID+"/Refresh?Recursive=true", nil)
	r4.RemoteAddr = "127.0.0.1:41234"
	rec4 := httptest.NewRecorder()
	h.ServeHTTP(rec4, r4)
	if rec4.Code != http.StatusNoContent {
		t.Fatalf("repeat refresh failed: %d", rec4.Code)
	}
	tasks2, _, _ := store.ListTasks(db.TaskFilter{Page: 1, PageSize: 20})
	if len(tasks2) != 1 {
		t.Fatalf("expected idempotent dedup (still 1 task), got %d", len(tasks2))
	}

	// Step 5: Also test POST /emby/Library/Media/Updated with a new file
	newDir := filepath.Join(srcDir, "JUVR-294")
	_ = os.MkdirAll(newDir, 0o755)
	newStrm := filepath.Join(newDir, "4k2.me@juvr00294_1_8k.strm")
	_ = os.WriteFile(newStrm, []byte("http://127.0.0.1:19798/static/0011/juvr294.mp4\n"), 0o644)
	body, _ := json.Marshal(map[string]any{
		"Updates": []map[string]string{{"Path": newStrm, "UpdateType": "Created"}},
	})
	r5 := httptest.NewRequest(http.MethodPost, "/emby/Library/Media/Updated", bytes.NewReader(body))
	r5.Header.Set("X-Emby-Token", "mtt_relay_test_key")
	r5.RemoteAddr = "8.8.8.8:12345" // Public IP allowed when X-Emby-Token matches!
	rec5 := httptest.NewRecorder()
	h.ServeHTTP(rec5, r5)
	if rec5.Code != http.StatusNoContent {
		t.Fatalf("Media/Updated failed: %d %s", rec5.Code, rec5.Body.String())
	}
	tasks3, _, _ := store.ListTasks(db.TaskFilter{Page: 1, PageSize: 20})
	if len(tasks3) != 2 {
		t.Fatalf("expected 2 total tasks after Media/Updated, got %d", len(tasks3))
	}
}
