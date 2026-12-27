package liteserver

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/mtt-project/mtt/internal/config"
	"github.com/mtt-project/mtt/internal/db"
	"github.com/mtt-project/mtt/internal/gateway"
	mediaserver "github.com/mtt-project/mtt/internal/integration/media_server"
	"github.com/mtt-project/mtt/internal/metatube"
	"github.com/mtt-project/mtt/internal/trailer"
)

func TestLiteServerStrictPortSeparationAndGatewayFlow(t *testing.T) {
	tmp := t.TempDir()
	boot := config.DefaultBootstrap()
	boot.DataDir = tmp
	boot.InitialUser = "admin"
	boot.InitialPass = "secret123"
	boot.APIKey = "mtt_lite_test_key"
	boot.WebUIListenAddr = ":9301"

	store, err := db.Open(filepath.Join(tmp, "mtt.db"), filepath.Join(tmp, "bak"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	mock := metatube.NewMockServer("mt-lite-tok")
	defer mock.Close()

	rt := config.DefaultRuntimeSettings(boot)
	rt.MetaTubeURL = mock.URL()
	rt.MetaTubeToken = "mt-lite-tok"
	rt.PublicBaseURL = "http://mtt-lite.lan:9300"
	var mu sync.RWMutex
	getRT := func() *config.RuntimeSettings { mu.RLock(); defer mu.RUnlock(); return rt }

	rm := metatube.NewResilienceManager(filepath.Join(tmp, "cache"))
	mt := metatube.NewClient(rt.MetaTubeURL, rt.MetaTubeToken, "", store, rm)
	tr := trailer.NewService(mt, "lite-hmac-secret", filepath.Join(tmp, "tmp"), rt)
	ms := mediaserver.NewService(mt, getRT, nil)
	authMgr, err := gateway.NewAuthManager(store, boot, "lite-hmac-secret")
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
		MediaServer: ms,
		SettingsMu:  &mu,
		Settings:    &rt,
		SaveRuntime: func(next *config.RuntimeSettings) error { return store.SaveRuntimeSettings(next) },
	})

	gw := srv.GatewayHandler()
	ui := srv.WebUIHandler()

	// 1. Gateway port /healthz reports edition="lite"
	rec := httptest.NewRecorder()
	gw.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"edition":"lite"`) {
		t.Fatalf("unexpected gateway /healthz: %d %s", rec.Code, rec.Body.String())
	}

	// 2. Gateway port root NEVER serves HTML WebUI, even with Accept: text/html
	rootReq := httptest.NewRequest(http.MethodGet, "/", nil)
	rootReq.Header.Set("Accept", "text/html")
	rootRec := httptest.NewRecorder()
	gw.ServeHTTP(rootRec, rootReq)
	if rootRec.Code != http.StatusOK || !strings.Contains(rootRec.Header().Get("Content-Type"), "application/json") || strings.Contains(rootRec.Body.String(), "<html") {
		t.Fatalf("gateway root must return pure JSON, got %d %s %s", rootRec.Code, rootRec.Header().Get("Content-Type"), rootRec.Body.String())
	}

	// 3. Gateway port MUST NOT expose admin routes like /api/v1/settings
	admReq := httptest.NewRequest(http.MethodGet, "/api/v1/settings?api_key=mtt_lite_test_key", nil)
	admRec := httptest.NewRecorder()
	gw.ServeHTTP(admRec, admReq)
	if admRec.Code != http.StatusNotFound {
		t.Fatalf("gateway port must not expose admin API, expected 404 got %d", admRec.Code)
	}

	// 4. Gateway port search cleans psoriasis & CID, ranks FANZA first
	srReq := httptest.NewRequest(http.MethodGet, "/v1/movies/search?q=4k2.me@ssis00001_1_8k", nil)
	srReq.RemoteAddr = "192.168.1.50:55555"
	srRec := httptest.NewRecorder()
	gw.ServeHTTP(srRec, srReq)
	if srRec.Code != http.StatusOK {
		t.Fatalf("gateway search failed: %d %s", srRec.Code, srRec.Body.String())
	}
	var sr struct {
		Data []metatube.MovieSearchResult `json:"data"`
	}
	_ = json.Unmarshal(srRec.Body.Bytes(), &sr)
	if len(sr.Data) == 0 || sr.Data[0].Provider != "FANZA" {
		t.Fatalf("expected FANZA ranked #1, got %+v", sr.Data)
	}

	// 5. Gateway port webhook accepts authenticated Emby payload & rejects unauthenticated
	unauthWH := httptest.NewRequest(http.MethodPost, "/api/v1/webhooks/mediaserver", bytes.NewBufferString(`{"Event":"system.notificationtest"}`))
	unauthRec := httptest.NewRecorder()
	gw.ServeHTTP(unauthRec, unauthWH)
	if unauthRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on unauthenticated webhook, got %d", unauthRec.Code)
	}

	okWH := httptest.NewRequest(http.MethodPost, "/api/v1/webhooks/mediaserver?api_key=mtt_lite_test_key", bytes.NewBufferString(`{"Event":"system.notificationtest"}`))
	okRec := httptest.NewRecorder()
	gw.ServeHTTP(okRec, okWH)
	if okRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on authenticated webhook, got %d %s", okRec.Code, okRec.Body.String())
	}

	// 6. Optional WebUI port serves HTML + Lite admin APIs
	uiRootRec := httptest.NewRecorder()
	ui.ServeHTTP(uiRootRec, httptest.NewRequest(http.MethodGet, "/", nil))
	if uiRootRec.Code != http.StatusOK || !strings.Contains(strings.ToLower(uiRootRec.Body.String()), "<html") {
		t.Fatalf("webui port must serve HTML SPA, got %d %s", uiRootRec.Code, uiRootRec.Body.String())
	}

	healthReq := httptest.NewRequest(http.MethodGet, "/api/v1/meta/health", nil)
	healthReq.Header.Set("X-API-Key", "mtt_lite_test_key")
	healthRec := httptest.NewRecorder()
	ui.ServeHTTP(healthRec, healthReq)
	if healthRec.Code != http.StatusOK || !strings.Contains(healthRec.Body.String(), `"metatube_ok":true`) {
		t.Fatalf("webui meta health failed: %d %s", healthRec.Code, healthRec.Body.String())
	}

	cleanReq := httptest.NewRequest(http.MethodPost, "/api/v1/cleaner/test", bytes.NewBufferString(`{"filename":"[hhd800.com]@ssis00001_1_8k.strm","live_search":true,"resolve_trailer":true}`))
	cleanReq.Header.Set("X-API-Key", "mtt_lite_test_key")
	cleanRec := httptest.NewRecorder()
	ui.ServeHTTP(cleanRec, cleanReq)
	if cleanRec.Code != http.StatusOK || !strings.Contains(cleanRec.Body.String(), `"SSIS-001"`) || !strings.Contains(cleanRec.Body.String(), `"FANZA"`) || !strings.Contains(cleanRec.Body.String(), `"signed_stream_url"`) {
		t.Fatalf("webui cleaner live test failed: %d %s", cleanRec.Code, cleanRec.Body.String())
	}

	bakReq := httptest.NewRequest(http.MethodPost, "/api/v1/db/backup", nil)
	bakReq.Header.Set("X-API-Key", "mtt_lite_test_key")
	bakRec := httptest.NewRecorder()
	ui.ServeHTTP(bakRec, bakReq)
	if bakRec.Code != http.StatusOK || !strings.Contains(bakRec.Body.String(), `"path"`) {
		t.Fatalf("webui db backup failed: %d %s", bakRec.Code, bakRec.Body.String())
	}

	// 7. Config helper IsWebUIDisabled
	for _, off := range []string{"", "off", "OFF", "false", "none", "disabled", "0"} {
		if !config.IsWebUIDisabled(off) {
			t.Fatalf("expected IsWebUIDisabled(%q) = true", off)
		}
	}
	if config.IsWebUIDisabled(":9301") {
		t.Fatalf("expected IsWebUIDisabled(\":9301\") = false")
	}
}
