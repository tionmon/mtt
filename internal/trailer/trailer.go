package trailer

import (
	"bufio"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/mtt-project/mtt/internal/config"
	"github.com/mtt-project/mtt/internal/fsutil"
	"github.com/mtt-project/mtt/internal/metatube"
	"github.com/mtt-project/mtt/internal/parser"
)

type Candidate struct {
	Provider string `json:"provider"`
	ID       string `json:"id"`
	URL      string `json:"url"`
	Type     string `json:"type"`    // mp4 | hls
	Quality  string `json:"quality"` // 4k | hhb | 1080p | hmb | 720p | mhb | ...
	Rank     int    `json:"rank"`
	Referer  string `json:"referer"`
}

type Service struct {
	mt          *metatube.Client
	hmacSecret  string
	localTmpDir string

	mu          sync.RWMutex
	cooldowns   map[string]time.Time // provider(lower) -> cooldown until
	proxyURL    string
	proxyMode   bool
	idleTimeout time.Duration
	cooldownDur time.Duration
	qualOrder   []string
	streamHTTP  *http.Client
}

func NewService(mt *metatube.Client, hmacSecret, localTmpDir string, rt *config.RuntimeSettings) *Service {
	s := &Service{
		mt:          mt,
		hmacSecret:  hmacSecret,
		localTmpDir: localTmpDir,
		cooldowns:   make(map[string]time.Time),
	}
	s.ApplySettings(rt)
	return s
}

func (s *Service) ApplySettings(rt *config.RuntimeSettings) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.proxyURL = strings.TrimSpace(rt.ProxyURL)
	s.proxyMode = rt.TrailerProxyMode
	idle := rt.TrailerIdleTimeoutSec
	if idle <= 0 {
		idle = 30
	}
	s.idleTimeout = time.Duration(idle) * time.Second
	cd := rt.TrailerCooldownMinutes
	if cd <= 0 {
		cd = 30
	}
	s.cooldownDur = time.Duration(cd) * time.Minute
	s.qualOrder = rt.TrailerQualityOrder
	if len(s.qualOrder) == 0 {
		s.qualOrder = []string{"4k", "hhb", "1080p", "hmb", "720p", "mhb", "576p", "540p", "mmb", "480p", "dmb_w", "dmb", "360p", "dm_w", "dm", "288p", "sm_w", "sm", "240p"}
	}
	// Stream client has NO overall Timeout; we enforce idle read timeout instead so large trailers never get cut off mid-stream.
	s.streamHTTP = &http.Client{
		Transport: config.NewHTTPTransport(s.proxyURL),
	}
}

// Sign builds a compact HMAC-SHA256 signature for Emby .strm & HLS segment URLs.
func (s *Service) Sign(payload string) string {
	mac := hmac.New(sha256.New, []byte(s.hmacSecret))
	mac.Write([]byte(payload))
	return hex.EncodeToString(mac.Sum(nil))[:24]
}

func (s *Service) Verify(payload, sig string) bool {
	if sig == "" {
		return false
	}
	expected := s.Sign(payload)
	return hmac.Equal([]byte(expected), []byte(sig))
}

// BuildDynamicSTRMURL generates a stable, signed mtt trailer endpoint for .strm files.
func (s *Service) BuildDynamicSTRMURL(publicBaseURL, number, provider, id string) string {
	base := strings.TrimRight(strings.TrimSpace(publicBaseURL), "/")
	if base == "" {
		base = "http://127.0.0.1:9300"
	}
	q := url.Values{}
	if provider != "" {
		q.Set("provider", provider)
	}
	if id != "" {
		q.Set("id", id)
	}
	sigPayload := "stream|" + strings.ToUpper(number) + "|" + provider + "|" + id
	q.Set("sig", s.Sign(sigPayload))
	return fmt.Sprintf("%s/api/v1/trailers/stream/%s?%s", base, url.PathEscape(number), q.Encode())
}

func (s *Service) IsCoolingDown(provider string) bool {
	key := strings.ToLower(strings.TrimSpace(provider))
	s.mu.RLock()
	until, ok := s.cooldowns[key]
	s.mu.RUnlock()
	if !ok {
		return false
	}
	if time.Now().After(until) {
		s.mu.Lock()
		delete(s.cooldowns, key)
		s.mu.Unlock()
		return false
	}
	return true
}

func (s *Service) MarkCooldown(provider string) {
	key := strings.ToLower(strings.TrimSpace(provider))
	if key == "" {
		return
	}
	s.mu.Lock()
	s.cooldowns[key] = time.Now().Add(s.cooldownDur)
	s.mu.Unlock()
}

func (s *Service) ClearCooldowns() {
	s.mu.Lock()
	s.cooldowns = map[string]time.Time{}
	s.mu.Unlock()
}

func (s *Service) CooldownSnapshot() map[string]time.Time {
	s.mu.RLock()
	defer s.mu.RUnlock()
	now := time.Now()
	out := make(map[string]time.Time)
	for k, v := range s.cooldowns {
		if v.After(now) {
			out[k] = v
		}
	}
	return out
}

// Resolve gathers playable trailer candidates across preferred and fallback providers,
// respecting 30-minute cooldowns and quality ladder ranking. Static MP4 results are cached;
// dynamic HLS (.m3u8) streams are NEVER cached persistently.
func (s *Service) Resolve(ctx context.Context, number, preferredProvider, preferredID string, skipProviders map[string]bool) ([]Candidate, error) {
	normNum := strings.ToUpper(strings.TrimSpace(number))
	cacheKey := fmt.Sprintf("tr:%s:%s:%s", normNum, strings.ToLower(preferredProvider), preferredID)

	if len(skipProviders) == 0 {
		var cached []Candidate
		if s.mt.Resilience().GetJSON("trailers", cacheKey, &cached) && len(cached) > 0 {
			var active []Candidate
			for _, c := range cached {
				if !s.IsCoolingDown(c.Provider) {
					active = append(active, c)
				}
			}
			if len(active) > 0 {
				return active, nil
			}
		}
	}

	var candidates []Candidate
	seenURL := make(map[string]bool)
	addFromInfo := func(info *metatube.MovieInfo) {
		if info == nil {
			return
		}
		pKey := strings.ToLower(info.Provider)
		if skipProviders[pKey] || s.IsCoolingDown(info.Provider) {
			return
		}
		if u := strings.TrimSpace(info.PreviewVideoURL); u != "" && !seenURL[u] {
			seenURL[u] = true
			t := "mp4"
			if isHLSURL(u) {
				t = "hls"
			}
			q, rank := s.detectQuality(u)
			baseCand := Candidate{
				Provider: info.Provider,
				ID:       info.ID,
				URL:      u,
				Type:     t,
				Quality:  q,
				Rank:     rank,
				Referer:  info.Homepage,
			}
			// Auto-rescue dead *.r18.com URLs (commonly returned by JAV321) -> live cc3001.dmm.co.jp
			// and expand DMM litevideo/freepv quality ladder (mhb_w -> dmb_w -> dm_w -> sm_w).
			if expanded := s.expandDMMFreepv(baseCand); len(expanded) > 0 {
				for _, ec := range expanded {
					if !seenURL[ec.URL] {
						seenURL[ec.URL] = true
						candidates = append(candidates, ec)
					}
				}
			} else {
				candidates = append(candidates, baseCand)
			}
		}
		if u := strings.TrimSpace(info.PreviewVideoHLSURL); u != "" && !seenURL[u] {
			seenURL[u] = true
			q, rank := s.detectQuality(u)
			candidates = append(candidates, Candidate{
				Provider: info.Provider,
				ID:       info.ID,
				URL:      u,
				Type:     "hls",
				Quality:  q,
				Rank:     rank + 1, // prefer direct MP4 at same resolution for seekability
				Referer:  info.Homepage,
			})
		}
	}

	// 1. Try preferred provider first.
	if preferredProvider != "" && preferredID != "" && !skipProviders[strings.ToLower(preferredProvider)] && !s.IsCoolingDown(preferredProvider) {
		if info, err := s.mt.GetMovieInfo(ctx, preferredProvider, preferredID, true); err == nil {
			addFromInfo(info)
		}
	}

	// 2. If no candidates yet (or caller wants full fallback list), query search across all MetaTube providers.
	if len(candidates) == 0 && normNum != "" {
		parsed := parser.ParsePath(normNum+".mp4", parser.DefaultCleanerConfig())
		hits, err := s.mt.SearchMovieWithFallback(ctx, parsed, normNum, "", "")
		if err == nil {
			tried := make(map[string]bool)
			for _, h := range hits {
				pk := strings.ToLower(h.Provider)
				if skipProviders[pk] || s.IsCoolingDown(h.Provider) || tried[pk+":"+h.ID] {
					continue
				}
				tried[pk+":"+h.ID] = true
				if info, err := s.mt.GetMovieInfo(ctx, h.Provider, h.ID, true); err == nil {
					addFromInfo(info)
				}
				if len(candidates) >= 4 {
					break
				}
			}
		}
	}

	if len(candidates) == 0 {
		return nil, fmt.Errorf("no trailer candidates available for %s", normNum)
	}

	sort.SliceStable(candidates, func(i, j int) bool {
		return candidates[i].Rank < candidates[j].Rank
	})

	// Cache ONLY static MP4 candidates; NEVER persist dynamic HLS playlists.
	var staticOnly []Candidate
	for _, c := range candidates {
		if c.Type != "hls" && !isHLSURL(c.URL) {
			staticOnly = append(staticOnly, c)
		}
	}
	if len(staticOnly) > 0 && len(skipProviders) == 0 {
		s.mt.Resilience().SetJSON("trailers", cacheKey, staticOnly, 2*time.Hour)
	}

	return candidates, nil
}

// ServeStream handles GET /api/v1/trailers/stream/{number} for Emby/Jellyfin .strm playback.
// Supports 302 direct redirect, MP4 Range passthrough, HLS .m3u8 URL rewriting, and automatic fallback+cooldown.
func (s *Service) ServeStream(w http.ResponseWriter, r *http.Request, number, publicBaseURL string) {
	provider := strings.TrimSpace(r.URL.Query().Get("provider"))
	id := strings.TrimSpace(r.URL.Query().Get("id"))
	modeOverride := strings.TrimSpace(r.URL.Query().Get("mode")) // proxy | redirect

	s.mu.RLock()
	useProxy := s.proxyMode
	s.mu.RUnlock()
	if modeOverride == "redirect" {
		useProxy = false
	} else if modeOverride == "proxy" {
		useProxy = true
	}

	candidates, err := s.Resolve(r.Context(), number, provider, id, nil)
	if err != nil || len(candidates) == 0 {
		http.Error(w, "no trailer found", http.StatusNotFound)
		return
	}

	if !useProxy && candidates[0].Type != "hls" {
		http.Redirect(w, r, candidates[0].URL, http.StatusFound)
		return
	}

	var lastErr error
	failedProviders := map[string]bool{}
	for _, cand := range candidates {
		if cand.Type == "hls" || isHLSURL(cand.URL) {
			err = s.proxyHLSPlaylist(w, r, cand, publicBaseURL)
		} else {
			err = s.proxyMP4Stream(w, r, cand)
		}
		if err == nil {
			return
		}
		lastErr = err
		failedProviders[cand.Provider] = true
	}
	for prov := range failedProviders {
		s.MarkCooldown(prov)
	}

	msg := "all trailer sources failed"
	if lastErr != nil {
		msg += ": " + lastErr.Error()
	}
	http.Error(w, msg, http.StatusBadGateway)
}

func (s *Service) proxyMP4Stream(w http.ResponseWriter, r *http.Request, cand Candidate) error {
	s.mu.RLock()
	hc := s.streamHTTP
	idle := s.idleTimeout
	s.mu.RUnlock()

	req, err := http.NewRequestWithContext(r.Context(), r.Method, cand.URL, nil)
	if err != nil {
		return err
	}
	if rng := r.Header.Get("Range"); rng != "" {
		req.Header.Set("Range", rng)
	}
	if cand.Referer != "" {
		req.Header.Set("Referer", cand.Referer)
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36")

	resp, err := hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		return fmt.Errorf("upstream %s HTTP %d", cand.Provider, resp.StatusCode)
	}

	for _, h := range []string{"Content-Type", "Content-Length", "Content-Range", "Accept-Ranges", "ETag", "Last-Modified"} {
		if v := resp.Header.Get(h); v != "" {
			w.Header().Set(h, v)
		}
	}
	if w.Header().Get("Content-Type") == "" {
		w.Header().Set("Content-Type", "video/mp4")
	}
	w.Header().Set("X-MTT-Trailer-Source", cand.Provider)
	w.WriteHeader(resp.StatusCode)

	if r.Method == http.MethodHead {
		return nil
	}
	_, _ = copyWithIdleTimeout(w, resp.Body, idle)
	return nil
}

var reHLSURI = regexp.MustCompile(`URI="([^"]+)"`)

func (s *Service) proxyHLSPlaylist(w http.ResponseWriter, r *http.Request, cand Candidate, publicBaseURL string) error {
	s.mu.RLock()
	hc := s.streamHTTP
	s.mu.RUnlock()

	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, cand.URL, nil)
	if err != nil {
		return err
	}
	if cand.Referer != "" {
		req.Header.Set("Referer", cand.Referer)
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36")

	resp, err := hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return fmt.Errorf("upstream HLS %s HTTP %d", cand.Provider, resp.StatusCode)
	}

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4*1024*1024))
	if err != nil {
		return err
	}

	baseURL, err := url.Parse(cand.URL)
	if err != nil {
		return err
	}
	rewritten := s.rewriteHLSManifest(string(raw), baseURL, cand.Referer, publicBaseURL)

	w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-MTT-Trailer-Source", cand.Provider)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(rewritten))
	return nil
}

func (s *Service) rewriteHLSManifest(manifest string, baseURL *url.URL, referer, publicBaseURL string) string {
	basePrefix := strings.TrimRight(publicBaseURL, "/")
	makeProxyURL := func(target string) string {
		resolved := target
		if ref, err := url.Parse(strings.TrimSpace(target)); err == nil {
			resolved = baseURL.ResolveReference(ref).String()
		}
		sig := s.Sign("seg|" + resolved + "|" + referer)
		q := url.Values{}
		q.Set("u", resolved)
		if referer != "" {
			q.Set("ref", referer)
		}
		q.Set("sig", sig)
		return basePrefix + "/api/v1/trailers/segment?" + q.Encode()
	}

	var out strings.Builder
	scanner := bufio.NewScanner(strings.NewReader(manifest))
	for scanner.Scan() {
		line := scanner.Text()
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			out.WriteString("\n")
			continue
		}
		if strings.HasPrefix(trimmed, "#") {
			// Rewrite URI="..." inside #EXT-X-KEY / #EXT-X-MAP / #EXT-X-MEDIA
			if strings.Contains(trimmed, `URI="`) {
				line = reHLSURI.ReplaceAllStringFunc(line, func(m string) string {
					sub := reHLSURI.FindStringSubmatch(m)
					if len(sub) < 2 {
						return m
					}
					return `URI="` + makeProxyURL(sub[1]) + `"`
				})
			}
			out.WriteString(line + "\n")
			continue
		}
		out.WriteString(makeProxyURL(trimmed) + "\n")
	}
	return out.String()
}

// ServeSegment handles GET /api/v1/trailers/segment?u=...&ref=...&sig=...
// Strict HMAC signature verification prevents open-proxy abuse.
func (s *Service) ServeSegment(w http.ResponseWriter, r *http.Request, publicBaseURL string) {
	targetURL := strings.TrimSpace(r.URL.Query().Get("u"))
	referer := strings.TrimSpace(r.URL.Query().Get("ref"))
	sig := strings.TrimSpace(r.URL.Query().Get("sig"))
	if targetURL == "" || !s.Verify("seg|"+targetURL+"|"+referer, sig) {
		http.Error(w, "invalid segment signature", http.StatusForbidden)
		return
	}

	s.mu.RLock()
	hc := s.streamHTTP
	idle := s.idleTimeout
	s.mu.RUnlock()

	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, targetURL, nil)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if referer != "" {
		req.Header.Set("Referer", referer)
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36")

	resp, err := hc.Do(req)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		http.Error(w, fmt.Sprintf("segment HTTP %d", resp.StatusCode), resp.StatusCode)
		return
	}

	// If this segment is a nested HLS sub-playlist, recursively rewrite it too.
	if isHLSURL(targetURL) || strings.Contains(strings.ToLower(resp.Header.Get("Content-Type")), "mpegurl") {
		raw, err := io.ReadAll(io.LimitReader(resp.Body, 4*1024*1024))
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		bu, _ := url.Parse(targetURL)
		w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write([]byte(s.rewriteHLSManifest(string(raw), bu, referer, publicBaseURL)))
		return
	}

	if ct := resp.Header.Get("Content-Type"); ct != "" {
		w.Header().Set("Content-Type", ct)
	}
	if cl := resp.Header.Get("Content-Length"); cl != "" {
		w.Header().Set("Content-Length", cl)
	}
	w.WriteHeader(resp.StatusCode)
	_, _ = copyWithIdleTimeout(w, resp.Body, idle)
}

// DownloadToFile downloads the highest-quality trailer candidate directly to dstMP4Path
// using idle timeout (never cutting off large trailers mid-download). Uses ffmpeg for HLS if present.
func (s *Service) DownloadToFile(ctx context.Context, number, provider, id, dstMP4Path string) (*Candidate, error) {
	candidates, err := s.Resolve(ctx, number, provider, id, nil)
	if err != nil {
		return nil, err
	}

	s.mu.RLock()
	hc := s.streamHTTP
	idle := s.idleTimeout
	s.mu.RUnlock()

	if err := os.MkdirAll(filepath.Dir(dstMP4Path), 0o755); err != nil {
		return nil, err
	}
	if s.localTmpDir != "" {
		if err := os.MkdirAll(s.localTmpDir, 0o755); err != nil {
			return nil, err
		}
	}

	var lastErr error
	for _, cand := range candidates {
		if cand.Type == "hls" || isHLSURL(cand.URL) {
			if _, lookErr := exec.LookPath("ffmpeg"); lookErr != nil {
				lastErr = errors.New("HLS trailer download requires ffmpeg")
				continue
			}
			tmpOut := filepath.Join(s.localTmpDir, fmt.Sprintf("trailer-%d.mp4", time.Now().UnixNano()))
			cmd := exec.CommandContext(ctx, "ffmpeg", "-y", "-loglevel", "error", "-i", cand.URL, "-c", "copy", "-bsf:a", "aac_adtstoasc", tmpOut)
			if out, err := cmd.CombinedOutput(); err != nil {
				_ = os.Remove(tmpOut)
				lastErr = fmt.Errorf("ffmpeg HLS failed: %v (%s)", err, strings.TrimSpace(string(out)))
				s.MarkCooldown(cand.Provider)
				continue
			}
			if err := fsutil.MoveFile(tmpOut, dstMP4Path); err != nil {
				_ = os.Remove(tmpOut)
				return nil, err
			}
			_ = fsutil.ApplyReadablePermissions(dstMP4Path)
			return &cand, nil
		}

		req, err := http.NewRequestWithContext(ctx, http.MethodGet, cand.URL, nil)
		if err != nil {
			lastErr = err
			continue
		}
		if cand.Referer != "" {
			req.Header.Set("Referer", cand.Referer)
		}
		resp, err := hc.Do(req)
		if err != nil {
			lastErr = err
			s.MarkCooldown(cand.Provider)
			continue
		}
		if resp.StatusCode >= 400 {
			resp.Body.Close()
			lastErr = fmt.Errorf("HTTP %d", resp.StatusCode)
			s.MarkCooldown(cand.Provider)
			continue
		}
		tmpOut := filepath.Join(s.localTmpDir, fmt.Sprintf("trailer-%d.mp4", time.Now().UnixNano()))
		f, err := os.OpenFile(tmpOut, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
		if err != nil {
			resp.Body.Close()
			return nil, err
		}
		written, copyErr := copyWithIdleTimeout(f, resp.Body, idle)
		_ = f.Sync()
		_ = f.Close()
		resp.Body.Close()
		if copyErr != nil || written < 4096 {
			_ = os.Remove(tmpOut)
			lastErr = fmt.Errorf("trailer download incomplete (%d bytes): %v", written, copyErr)
			s.MarkCooldown(cand.Provider)
			continue
		}
		if err := fsutil.MoveFile(tmpOut, dstMP4Path); err != nil {
			_ = os.Remove(tmpOut)
			return nil, err
		}
		_ = fsutil.ApplyReadablePermissions(dstMP4Path)
		return &cand, nil
	}
	return nil, fmt.Errorf("failed downloading trailer: %v", lastErr)
}

func (s *Service) detectQuality(rawURL string) (string, int) {
	lower := strings.ToLower(rawURL)
	s.mu.RLock()
	order := s.qualOrder
	s.mu.RUnlock()
	for idx, q := range order {
		ql := strings.ToLower(q)
		if strings.Contains(lower, "_"+ql) || strings.Contains(lower, "-"+ql) || strings.Contains(lower, "/"+ql) || strings.Contains(lower, ql+".") {
			return ql, idx * 2
		}
	}
	return "default", len(order) * 2
}

var reDMMFreepv = regexp.MustCompile(`(?i)^https?://[^/]*(?:r18\.com|dmm\.co\.jp)(/litevideo/freepv/.+?)_(?:hhb_w|hhb|hmb_w|hmb|mhb_w|mhb|mmb_w|mmb|dmb_w|dmb|dm_w|dm|sm_w|sm)\.mp4(\?.*)?$`)

// expandDMMFreepv rescues defunct *.r18.com URLs onto live https://cc3001.dmm.co.jp
// and builds an ordered HD-to-SD fallback ladder (mhb_w -> dmb_w -> dm_w -> sm_w).
func (s *Service) expandDMMFreepv(base Candidate) []Candidate {
	m := reDMMFreepv.FindStringSubmatch(base.URL)
	if len(m) < 2 {
		return nil
	}
	pathPrefix := m[1]
	ladders := []string{"mhb_w", "dmb_w", "dm_w", "sm_w"}
	out := make([]Candidate, 0, len(ladders))
	for _, suf := range ladders {
		u := "https://cc3001.dmm.co.jp" + pathPrefix + "_" + suf + ".mp4"
		q, rank := s.detectQuality(u)
		out = append(out, Candidate{
			Provider: base.Provider,
			ID:       base.ID,
			URL:      u,
			Type:     "mp4",
			Quality:  q,
			Rank:     rank,
			Referer:  "https://www.dmm.co.jp/",
		})
	}
	return out
}

func isHLSURL(u string) bool {
	lower := strings.ToLower(u)
	return strings.Contains(lower, ".m3u8")
}

// copyWithIdleTimeout copies bytes from src to dst and aborts only if no bytes arrive
// for idleTimeout duration, preventing long HD trailer streams from being killed prematurely.
func copyWithIdleTimeout(dst io.Writer, src io.Reader, idleTimeout time.Duration) (int64, error) {
	if idleTimeout <= 0 {
		return io.Copy(dst, src)
	}
	type readRes struct {
		n   int
		err error
	}
	buf := make([]byte, 32*1024)
	var total int64
	timer := time.NewTimer(idleTimeout)
	defer timer.Stop()

	for {
		ch := make(chan readRes, 1)
		go func() {
			n, err := src.Read(buf)
			ch <- readRes{n: n, err: err}
		}()
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
		timer.Reset(idleTimeout)

		select {
		case <-timer.C:
			return total, errors.New("stream idle timeout")
		case res := <-ch:
			if res.n > 0 {
				nw, werr := dst.Write(buf[:res.n])
				total += int64(nw)
				if werr != nil {
					return total, werr
				}
			}
			if res.err == io.EOF {
				return total, nil
			}
			if res.err != nil {
				return total, res.err
			}
		}
	}
}
