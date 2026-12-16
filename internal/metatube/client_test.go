package metatube

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/mtt-project/mtt/internal/config"
	"github.com/mtt-project/mtt/internal/db"
	"github.com/mtt-project/mtt/internal/parser"
)

func TestClientMockSearchTranslateAndProxyCache(t *testing.T) {
	ms := NewMockServer("secret-tok")
	defer ms.Close()

	dir := t.TempDir()
	store, err := db.Open(filepath.Join(dir, "mtt.db"), filepath.Join(dir, "bak"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer store.Close()

	rm := NewResilienceManager(filepath.Join(dir, "cache"))
	cli := NewClient(ms.URL(), "secret-tok", "", store, rm)

	ctx := context.Background()
	info, err := cli.Health(ctx)
	if err != nil || info.App != "metatube" {
		t.Fatalf("Health failed: %+v err=%v", info, err)
	}

	// Maker-prefix fallback: search GANA-2348 matches MGS:200gana-2348
	parsed := parser.ParsePath("/dl/200GANA-2348.mp4", parser.DefaultCleanerConfig())
	hits, err := cli.SearchMovieWithFallback(ctx, parsed, "", "", "")
	if err != nil || len(hits) == 0 || hits[0].Provider != "MGS" {
		t.Fatalf("SearchMovieWithFallback failed: hits=%+v err=%v", hits, err)
	}

	// Translation cache hit prevents duplicate upstream calls
	rt := config.DefaultRuntimeSettings(config.DefaultBootstrap())
	rt.TranslatePrimaryEngine = "googlefree"
	tr1, _, err := cli.Translate(ctx, "テスト作品", "ja", "zh-CN", rt, false)
	if err != nil || tr1 != "[ZH] テスト作品" {
		t.Fatalf("Translate 1 failed: %q err=%v", tr1, err)
	}
	tr2, eng2, err := cli.Translate(ctx, "テスト作品", "ja", "zh-CN", rt, false)
	if err != nil || tr2 != tr1 || ms.TranslateCnt != 1 {
		t.Fatalf("Translate cache miss: tr2=%q eng=%q upstreamCalls=%d", tr2, eng2, ms.TranslateCnt)
	}

	// Image disk proxy cache
	h := cli.ProxyHandler("/proxy/metatube")
	req1 := httptest.NewRequest(http.MethodGet, "/proxy/metatube/v1/images/primary/FANZA/ssis00001?pos=0.5&sig=abc", nil)
	rec1 := httptest.NewRecorder()
	h(rec1, req1)
	if rec1.Code != http.StatusOK || rec1.Header().Get("X-MTT-Cache") != "MISS" {
		t.Fatalf("proxy 1 failed: code=%d cache=%s", rec1.Code, rec1.Header().Get("X-MTT-Cache"))
	}
	req2 := httptest.NewRequest(http.MethodGet, "/proxy/metatube/v1/images/primary/FANZA/ssis00001?pos=0.5&sig=abc", nil)
	rec2 := httptest.NewRecorder()
	h(rec2, req2)
	if rec2.Code != http.StatusOK || rec2.Header().Get("X-MTT-Cache") != "HIT" {
		t.Fatalf("proxy 2 should hit disk cache: code=%d cache=%s", rec2.Code, rec2.Header().Get("X-MTT-Cache"))
	}
}
