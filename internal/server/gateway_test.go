package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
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

func TestMetaTubeGatewaySearchEnrichAndTranslateCache(t *testing.T) {
	tmp := t.TempDir()
	boot := config.DefaultBootstrap()
	boot.DataDir = tmp

	store, err := db.Open(filepath.Join(tmp, "mtt.db"), filepath.Join(tmp, "bak"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	mock := metatube.NewMockServer("mt-gw-tok")
	defer mock.Close()

	rt := config.DefaultRuntimeSettings(boot)
	rt.MetaTubeURL = mock.URL()
	rt.MetaTubeToken = "mt-gw-tok"
	rt.PublicBaseURL = "http://mtt.lan:9300"
	var mu sync.RWMutex
	getRT := func() *config.RuntimeSettings { mu.RLock(); defer mu.RUnlock(); return rt }

	rm := metatube.NewResilienceManager(filepath.Join(tmp, "cache"))
	mt := metatube.NewClient(rt.MetaTubeURL, rt.MetaTubeToken, "", store, rm)
	tr := trailer.NewService(mt, "gw-hmac-secret", filepath.Join(tmp, "tmp"), rt)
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
	authMgr, _ := NewAuthManager(store, boot, "gw-hmac-secret")

	srv := New(Deps{
		Bootstrap: boot, Store: store, Auth: authMgr, MetaTube: mt, Resilience: rm,
		Trailers: tr, Organizer: org, Trash: trsh, Washer: wsh, Scheduler: sched,
		EventBus: bus, Watcher: wtch, Crop: crp, Subtitle: sub, Preview: prv,
		QB: qb, MediaServer: ms, Notify: ntf, Audit: aud,
		SettingsMu: &mu, Settings: &rt, SaveRuntime: func(*config.RuntimeSettings) error { return nil },
	})
	h := srv.Handler()

	// 1. Search with psoriasis + compact CID (LAN IP RemoteAddr allowed cleanly)
	req := httptest.NewRequest(http.MethodGet, "/v1/movies/search?q=4k2.me@ssis00001_1_8k&fallback=true", nil)
	req.RemoteAddr = "192.168.1.164:54321"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("gateway search failed: %d %s", rec.Code, rec.Body.String())
	}
	var sr struct {
		Data []metatube.MovieSearchResult `json:"data"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &sr)
	if len(sr.Data) == 0 || sr.Data[0].Provider != "FANZA" {
		t.Fatalf("expected FANZA ranked #1, got %+v", sr.Data)
	}

	// 2. MovieInfo for JavBus:SSIS-001 (has 0 stills & 0 trailer in MockServer)
	// Gateway MUST cross-source backfill 3 stills from FANZA AND inject signed dynamic trailer URL!
	infoReq := httptest.NewRequest(http.MethodGet, "/v1/movies/JavBus/SSIS-001?lazy=true", nil)
	infoReq.RemoteAddr = "192.168.1.164:54321"
	infoRec := httptest.NewRecorder()
	h.ServeHTTP(infoRec, infoReq)
	if infoRec.Code != http.StatusOK {
		t.Fatalf("gateway movie info failed: %d %s", infoRec.Code, infoRec.Body.String())
	}
	var ir struct {
		Data metatube.MovieInfo `json:"data"`
	}
	_ = json.Unmarshal(infoRec.Body.Bytes(), &ir)
	if len(ir.Data.PreviewImages) != 3 {
		t.Fatalf("expected 3 cross-source stills merged into JavBus:SSIS-001, got %d", len(ir.Data.PreviewImages))
	}
	if !strings.HasPrefix(ir.Data.PreviewVideoURL, "http://mtt.lan:9300/api/v1/trailers/stream/SSIS-001?") {
		t.Fatalf("expected signed dynamic trailer injected, got %q", ir.Data.PreviewVideoURL)
	}

	// 3. Gateway translate caches in SQLite (2nd call hits cache, upstream TranslateCnt stays 1!)
	for i := 0; i < 2; i++ {
		trReq := httptest.NewRequest(http.MethodGet, "/v1/translate?q=禁欲の果て&from=ja&to=zh-CN&engine=googlefree", nil)
		trReq.RemoteAddr = "127.0.0.1:12345"
		trRec := httptest.NewRecorder()
		h.ServeHTTP(trRec, trReq)
		if trRec.Code != http.StatusOK || !strings.Contains(trRec.Body.String(), "[ZH] 禁欲の果て") {
			t.Fatalf("gateway translate #%d failed: %d %s", i+1, trRec.Code, trRec.Body.String())
		}
	}
	if mock.TranslateCnt != 1 {
		t.Fatalf("expected SQLite translation cache to prevent duplicate upstream call, got %d calls", mock.TranslateCnt)
	}

	// 4. Public non-LAN IP without Bearer token MUST be rejected (401)
	pubReq := httptest.NewRequest(http.MethodGet, "/v1/movies/search?q=SSIS-001", nil)
	pubReq.RemoteAddr = "8.8.8.8:44321"
	pubRec := httptest.NewRecorder()
	h.ServeHTTP(pubRec, pubReq)
	if pubRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for unauthenticated public IP, got %d", pubRec.Code)
	}
}
