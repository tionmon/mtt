package trailer

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mtt-project/mtt/internal/config"
	"github.com/mtt-project/mtt/internal/db"
	"github.com/mtt-project/mtt/internal/metatube"
)

func TestTrailerMP4RangeHLSRewriteAndCooldown(t *testing.T) {
	tmp := t.TempDir()
	store, err := db.Open(filepath.Join(tmp, "mtt.db"), filepath.Join(tmp, "bak"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer store.Close()

	mock := metatube.NewMockServer("tok-trailer")
	defer mock.Close()

	rt := config.DefaultRuntimeSettings(config.DefaultBootstrap())
	rt.MetaTubeURL = mock.URL()
	rt.MetaTubeToken = "tok-trailer"
	rt.TrailerProxyMode = true

	rm := metatube.NewResilienceManager(filepath.Join(tmp, "cache"))
	client := metatube.NewClient(rt.MetaTubeURL, rt.MetaTubeToken, "", store, rm)
	svc := NewService(client, "test-hmac-secret-1234", filepath.Join(tmp, "tmp"), rt)

	// 1. HMAC Sign / Verify
	sig := svc.Sign("stream|SSIS-001|FANZA|ssis00001")
	if !svc.Verify("stream|SSIS-001|FANZA|ssis00001", sig) {
		t.Fatalf("HMAC verify failed for valid signature")
	}
	if svc.Verify("stream|SSIS-001|FANZA|ssis00001", "forged-sig") {
		t.Fatalf("HMAC verify should reject forged signature")
	}

	// 2. Dynamic STRM URL generation
	strmURL := svc.BuildDynamicSTRMURL("http://mtt:9300", "SSIS-001", "FANZA", "ssis00001")
	if !strings.Contains(strmURL, "/api/v1/trailers/stream/SSIS-001?") || !strings.Contains(strmURL, "sig=") {
		t.Fatalf("unexpected dynamic STRM URL: %s", strmURL)
	}

	// 3. MP4 Range passthrough (206 Partial Content)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/trailers/stream/SSIS-001?provider=FANZA&id=ssis00001", nil)
	req.Header.Set("Range", "bytes=0-15")
	rec := httptest.NewRecorder()
	svc.ServeStream(rec, req, "SSIS-001", "http://mtt:9300")
	if rec.Code != http.StatusPartialContent {
		t.Fatalf("expected 206 Partial Content, got %d (%s)", rec.Code, rec.Body.String())
	}
	if rec.Body.Len() != 16 {
		t.Fatalf("expected 16 ranged bytes, got %d", rec.Body.Len())
	}
	if rec.Header().Get("X-MTT-Trailer-Source") != "FANZA" {
		t.Fatalf("expected X-MTT-Trailer-Source=FANZA, got %q", rec.Header().Get("X-MTT-Trailer-Source"))
	}

	// 4. HLS .m3u8 manifest rewriting + segment HMAC enforcement + no-cache check
	hlsReq := httptest.NewRequest(http.MethodGet, "/api/v1/trailers/stream/200GANA-2348?provider=MGS&id=200gana-2348", nil)
	hlsRec := httptest.NewRecorder()
	svc.ServeStream(hlsRec, hlsReq, "200GANA-2348", "http://mtt:9300")
	if hlsRec.Code != http.StatusOK {
		t.Fatalf("expected 200 for HLS playlist, got %d (%s)", hlsRec.Code, hlsRec.Body.String())
	}
	body := hlsRec.Body.String()
	if !strings.Contains(body, "http://mtt:9300/api/v1/trailers/segment?") || !strings.Contains(body, "sig=") {
		t.Fatalf("HLS playlist not rewritten with signed segment proxy URLs:\n%s", body)
	}
	if hlsRec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("expected Cache-Control: no-store for HLS, got %q", hlsRec.Header().Get("Cache-Control"))
	}

	// Verify HLS was NOT cached persistently
	var cachedHLS []Candidate
	if client.Resilience().GetJSON("trailers", "tr:200GANA-2348:mgs:200gana-2348", &cachedHLS) {
		t.Fatalf("HLS stream should NEVER be cached persistently")
	}

	// Extract first rewritten segment URL and fetch it via ServeSegment
	var segURL string
	for _, line := range strings.Split(body, "\n") {
		if strings.HasPrefix(line, "http://mtt:9300/api/v1/trailers/segment?") {
			segURL = strings.TrimSpace(line)
			break
		}
	}
	if segURL == "" {
		t.Fatalf("no rewritten segment URL found")
	}
	parsedSeg, _ := url.Parse(segURL)
	segRec := httptest.NewRecorder()
	svc.ServeSegment(segRec, httptest.NewRequest(http.MethodGet, parsedSeg.RequestURI(), nil), "http://mtt:9300")
	if segRec.Code != http.StatusOK || segRec.Body.Len() < 1024 {
		t.Fatalf("signed HLS segment proxy failed: status=%d len=%d", segRec.Code, segRec.Body.Len())
	}

	// Tampered signature must return 403 Forbidden (preventing open-proxy abuse)
	badSegRec := httptest.NewRecorder()
	svc.ServeSegment(badSegRec, httptest.NewRequest(http.MethodGet, "/api/v1/trailers/segment?u=http://example.com/a.ts&sig=bad", nil), "http://mtt:9300")
	if badSegRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden for forged segment signature, got %d", badSegRec.Code)
	}

	// 5. Cooldown mechanism
	svc.MarkCooldown("FANZA")
	if !svc.IsCoolingDown("fanza") {
		t.Fatalf("expected FANZA to be in cooldown")
	}
	svc.ClearCooldowns()
	if svc.IsCoolingDown("FANZA") {
		t.Fatalf("expected cooldown cleared")
	}

	// 6. Dead r18.com -> live cc3001.dmm.co.jp 1080p->SD quality ladder rescue & FANZA /pv/ hhb upgrade
	rescued := svc.expandDMM(Candidate{
		Provider: "JAV321",
		ID:       "ipx00177",
		URL:      "http://awspv3001.r18.com/litevideo/freepv/i/ipx/ipx00177/ipx00177_dmb_w.mp4",
	})
	if len(rescued) < 4 || !strings.HasPrefix(rescued[0].URL, "https://cc3001.dmm.co.jp/litevideo/freepv/i/ipx/ipx00177/ipx00177_hhb_w.mp4") {
		t.Fatalf("unexpected r18.com rescue candidates: %+v", rescued)
	}
	upgraded := svc.expandDMM(Candidate{
		Provider: "FANZA",
		ID:       "sone00400",
		URL:      "https://tencc3001.dmm.co.jp/pv/TOK123/sone00400mhb.mp4",
	})
	if len(upgraded) < 3 || upgraded[0].URL != "https://tencc3001.dmm.co.jp/pv/TOK123/sone00400hhb.mp4" || upgraded[1].URL != "https://tencc3001.dmm.co.jp/pv/TOK123/sone00400hmb.mp4" {
		t.Fatalf("unexpected FANZA /pv/ 1080p upgrade candidates: %+v", upgraded)
	}

	// 7. DownloadToFile MP4
	dstMP4 := filepath.Join(tmp, "out", "SSIS-001-trailer.mp4")
	cand, err := svc.DownloadToFile(context.Background(), "SSIS-001", "FANZA", "ssis00001", dstMP4)
	if err != nil {
		t.Fatalf("DownloadToFile failed: %v", err)
	}
	if cand.Provider != "FANZA" {
		t.Fatalf("expected FANZA candidate, got %+v", cand)
	}
	st, err := os.Stat(dstMP4)
	if err != nil || st.Size() < 4096 {
		t.Fatalf("expected downloaded mp4 file >= 4KB, got err=%v size=%v", err, st)
	}
}
