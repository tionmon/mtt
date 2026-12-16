package server

import (
	"bytes"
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

func TestServerAuthCleanerBridgeAndSanitizedLogExport(t *testing.T) {
	tmp := t.TempDir()
	boot := config.DefaultBootstrap()
	boot.DataDir = tmp

	store, err := db.Open(filepath.Join(tmp, "mtt.db"), filepath.Join(tmp, "bak"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	mock := metatube.NewMockServer("mt-secret-token-999")
	defer mock.Close()

	rt := config.DefaultRuntimeSettings(boot)
	rt.MetaTubeURL = mock.URL()
	rt.MetaTubeToken = "mt-secret-token-999"
	rt.MediaServerAPIKey = "emby-super-secret-xyz"
	var mu sync.RWMutex
	getRT := func() *config.RuntimeSettings { mu.RLock(); defer mu.RUnlock(); return rt }

	rm := metatube.NewResilienceManager(filepath.Join(tmp, "cache"))
	mt := metatube.NewClient(rt.MetaTubeURL, rt.MetaTubeToken, "", store, rm)
	tr := trailer.NewService(mt, "hmac-secret-test", filepath.Join(tmp, "tmp"), rt)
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

	authMgr, err := NewAuthManager(store, boot, "hmac-secret-test")
	if err != nil {
		t.Fatal(err)
	}

	srv := New(Deps{
		Bootstrap:   boot,
		Store:       store,
		Auth:        authMgr,
		MetaTube:    mt,
		Resilience:  rm,
		Trailers:    tr,
		Organizer:   org,
		Trash:       trsh,
		Washer:      wsh,
		Scheduler:   sched,
		EventBus:    bus,
		Watcher:     wtch,
		Crop:        crp,
		Subtitle:    sub,
		Preview:     prv,
		QB:          qb,
		MediaServer: ms,
		Notify:      ntf,
		Audit:       aud,
		SettingsMu:  &mu,
		Settings:    &rt,
		SaveRuntime: func(next *config.RuntimeSettings) error { return nil },
	})
	h := srv.Handler()

	// 1. Protected route rejects unauthenticated access (401)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/stats/overview", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 before setup/login, got %d", rec.Code)
	}

	// 2. First-run setup returns API key and sets session cookie
	setupBody := bytes.NewBufferString(`{"username":"admin","password":"password123"}`)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/auth/setup", setupBody))
	if rec.Code != http.StatusOK {
		t.Fatalf("setup failed: %d %s", rec.Code, rec.Body.String())
	}
	var setupRes struct {
		APIKey string `json:"api_key"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &setupRes)
	if !strings.HasPrefix(setupRes.APIKey, "mtt_") {
		t.Fatalf("expected generated API key, got %q", setupRes.APIKey)
	}

	// 3. Online cleaner tester via API Key
	cleanReq := httptest.NewRequest(http.MethodPost, "/api/v1/cleaner/test", bytes.NewBufferString(`{"filenames":["[hhd800.com]@SSIS-001-4K-C.mp4"]}`))
	cleanReq.Header.Set("X-API-Key", setupRes.APIKey)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, cleanReq)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"SSIS-001"`) {
		t.Fatalf("cleaner/test failed: %d %s", rec.Code, rec.Body.String())
	}

	// 4. Empty task cancel batch must be rejected (400)
	cancelReq := httptest.NewRequest(http.MethodPost, "/api/v1/tasks/cancel", bytes.NewBufferString(`{"ids":[]}`))
	cancelReq.Header.Set("X-API-Key", setupRes.APIKey)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, cancelReq)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for empty cancel batch, got %d", rec.Code)
	}

	// 5. Bridge inventory check
	bridgeReq := httptest.NewRequest(http.MethodGet, "/api/v1/bridge/check?number=SSIS-001", nil)
	bridgeReq.Header.Set("X-API-Key", setupRes.APIKey)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, bridgeReq)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"exists":false`) {
		t.Fatalf("bridge check failed: %d %s", rec.Code, rec.Body.String())
	}

	// 6. Sanitized log export redacts secrets & IP addresses
	store.AddEventLog("test", "info", "token=mt-secret-token-999 emby=emby-super-secret-xyz ip=192.168.1.164:18080", nil)
	expReq := httptest.NewRequest(http.MethodGet, "/api/v1/logs/export", nil)
	expReq.Header.Set("X-API-Key", setupRes.APIKey)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, expReq)
	exported := rec.Body.String()
	if strings.Contains(exported, "mt-secret-token-999") || strings.Contains(exported, "emby-super-secret-xyz") || strings.Contains(exported, "192.168.1.164") {
		t.Fatalf("sanitized log export leaked sensitive data:\n%s", exported)
	}
	if !strings.Contains(exported, "[REDACTED_SECRET]") || !strings.Contains(exported, "[REDACTED_IP]") {
		t.Fatalf("expected redaction markers in log export:\n%s", exported)
	}

	// 7. HMAC trailer stream rejects forged signature and serves valid signature without session cookie!
	badTr := httptest.NewRecorder()
	h.ServeHTTP(badTr, httptest.NewRequest(http.MethodGet, "/api/v1/trailers/stream/SSIS-001?provider=FANZA&id=ssis00001&sig=bad", nil))
	if badTr.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for forged trailer stream signature, got %d", badTr.Code)
	}
	validURL := tr.BuildDynamicSTRMURL("http://mtt", "SSIS-001", "FANZA", "ssis00001")
	validPath := strings.TrimPrefix(validURL, "http://mtt")
	okTrReq := httptest.NewRequest(http.MethodGet, validPath, nil)
	okTrReq.Header.Set("Range", "bytes=0-15")
	okTr := httptest.NewRecorder()
	h.ServeHTTP(okTr, okTrReq)
	if okTr.Code != http.StatusPartialContent {
		t.Fatalf("expected 206 for valid HMAC trailer stream without cookie, got %d (%s)", okTr.Code, okTr.Body.String())
	}
}
