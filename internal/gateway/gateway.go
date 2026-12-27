package gateway

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/mtt-project/mtt/internal/config"
	"github.com/mtt-project/mtt/internal/db"
	"github.com/mtt-project/mtt/internal/fsutil"
	mediaserver "github.com/mtt-project/mtt/internal/integration/media_server"
	"github.com/mtt-project/mtt/internal/metatube"
	"github.com/mtt-project/mtt/internal/parser"
	"github.com/mtt-project/mtt/internal/trailer"
)

const AppVersion = "0.2.0"

// providerPriority ranks providers with native HD covers, multi-stills, and trailers higher.
var providerPriority = map[string]int{
	"FANZA":     1,
	"MGS":       2,
	"FC2":       3,
	"SOD":       4,
	"PRESTIGE":  5,
	"JAV321":    6,
	"JAVBUS":    7,
	"JAVDB":     8,
	"DUGA":      9,
	"CARIBBEAN": 10,
	"1PONDO":    11,
	"HEYZO":     12,
}

type Deps struct {
	Edition            string // "plus" | "lite"
	Store              *db.Store
	Auth               *AuthManager
	MetaTube           *metatube.Client
	Trailers           *trailer.Service
	MediaServer        *mediaserver.Service
	GetSettings        func() *config.RuntimeSettings
	CustomPosterLookup func(provider, id string) string
}

// Handler encapsulates the MetaTube-compatible enhanced gateway, dynamic trailer streaming,
// and Emby/Jellyfin webhook ingestion shared cleanly by both Plus and Lite editions.
type Handler struct {
	d Deps
}

func New(d Deps) *Handler {
	if d.Edition == "" {
		d.Edition = "plus"
	}
	return &Handler{d: d}
}

func (h *Handler) RegisterCoreRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /healthz", h.HandleHealthz)
	h.RegisterTrailerRoutes(mux)
	h.RegisterGatewayRoutes(mux)
	h.RegisterWebhookRoute(mux)
}

func (h *Handler) RegisterTrailerRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/trailers/stream/{number}", h.HandleTrailerStream)
	mux.HandleFunc("HEAD /api/v1/trailers/stream/{number}", h.HandleTrailerStream)
	mux.HandleFunc("GET /api/v1/trailers/segment", h.HandleTrailerSegment)
}

func (h *Handler) RegisterWebhookRoute(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/v1/webhooks/mediaserver", h.RequireAuth(h.HandleMediaServerWebhook))
}

func (h *Handler) RegisterGatewayRoutes(mux *http.ServeMux) {
	gwAuth := h.RequireGatewayAuth

	mux.HandleFunc("GET /v1/providers", h.HandleProviders)
	mux.HandleFunc("GET /v1/movies/search", gwAuth(h.HandleMovieSearch))
	mux.HandleFunc("GET /v1/movies/{provider}/{id}", gwAuth(h.HandleMovieInfo))
	mux.HandleFunc("GET /v1/actors/search", gwAuth(h.HandleActorSearch))
	mux.HandleFunc("GET /v1/actors/{provider}/{id}", gwAuth(h.HandleActorInfo))
	mux.HandleFunc("GET /v1/images/{kind}/{provider}/{id}", h.HandleImage)
	mux.HandleFunc("GET /v1/translate", gwAuth(h.HandleTranslate))

	mux.HandleFunc("GET /gateway", h.HandleGatewayRoot)
	mux.HandleFunc("GET /gateway/", h.HandleGatewayRoot)
	mux.HandleFunc("GET /gateway/v1/providers", h.HandleProviders)
	mux.HandleFunc("GET /gateway/v1/movies/search", gwAuth(h.HandleMovieSearch))
	mux.HandleFunc("GET /gateway/v1/movies/{provider}/{id}", gwAuth(h.HandleMovieInfo))
	mux.HandleFunc("GET /gateway/v1/actors/search", gwAuth(h.HandleActorSearch))
	mux.HandleFunc("GET /gateway/v1/actors/{provider}/{id}", gwAuth(h.HandleActorInfo))
	mux.HandleFunc("GET /gateway/v1/images/{kind}/{provider}/{id}", h.HandleImage)
	mux.HandleFunc("GET /gateway/v1/translate", gwAuth(h.HandleTranslate))
}

func (h *Handler) RequireAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ok, _ := h.d.Auth.IsAuthenticated(r)
		if !ok {
			writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "unauthorized"})
			return
		}
		next(w, r)
	}
}

// RequireGatewayAuth accepts authenticated API Key / Bearer token / Session cookie,
// OR private RFC1918 LAN / loopback requests for frictionless Emby plugin pairing.
func (h *Handler) RequireGatewayAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if ok, _ := h.d.Auth.IsAuthenticated(r); ok {
			next(w, r)
			return
		}
		if isPrivateLANRequest(r) {
			next(w, r)
			return
		}
		writeGatewayError(w, http.StatusUnauthorized, "Unauthorized")
	}
}

func isPrivateLANRequest(r *http.Request) bool {
	host, _, err := net.SplitHostPort(strings.TrimSpace(r.RemoteAddr))
	if err != nil {
		host = strings.TrimSpace(r.RemoteAddr)
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return false
	}
	return ip.IsLoopback() || ip.IsPrivate()
}

func (h *Handler) HandleHealthz(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"status":  "ok",
		"app":     "mtt",
		"edition": h.d.Edition,
		"version": AppVersion,
	})
}

func (h *Handler) HandleGatewayRoot(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"data": map[string]any{
			"app":     "metatube",
			"edition": h.d.Edition,
			"version": fmt.Sprintf("mtt-%s-%s", h.d.Edition, AppVersion),
		},
	})
}

// TryHandleRootRedirect handles GET /?redirect={Provider}:{ID} for Emby MetaTube external links.
func (h *Handler) TryHandleRootRedirect(w http.ResponseWriter, r *http.Request) bool {
	if r.URL.Path != "/" || r.Method != http.MethodGet {
		return false
	}
	redir := strings.TrimSpace(r.URL.Query().Get("redirect"))
	if redir == "" {
		return false
	}
	parts := strings.SplitN(redir, ":", 2)
	if len(parts) != 2 {
		return false
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	if info, err := h.d.MetaTube.GetMovieInfo(ctx, parts[0], parts[1], true); err == nil && info.Homepage != "" {
		http.Redirect(w, r, info.Homepage, http.StatusFound)
		return true
	}
	return false
}

func (h *Handler) HandleProviders(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	provs, err := h.d.MetaTube.Providers(ctx)
	if err != nil {
		writeGatewayError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": provs})
}

// HandleMovieSearch cleans filename psoriasis (4k2.me@, [hhd800.com]@, etc.),
// decodes zero-padded FANZA CIDs (juvr00294 -> JUVR-294), filters out fuzzy mismatches,
// and ranks rich HD providers first.
func (h *Handler) HandleMovieSearch(w http.ResponseWriter, r *http.Request) {
	rawQ := strings.TrimSpace(r.URL.Query().Get("q"))
	provider := strings.TrimSpace(r.URL.Query().Get("provider"))
	fallback := r.URL.Query().Get("fallback") != "false"
	if rawQ == "" {
		writeGatewayError(w, http.StatusBadRequest, "q parameter is required")
		return
	}

	rt := h.d.GetSettings()
	cleanerCfg := parser.CleanerConfig{
		Words:          rt.CleanerWords,
		Regexes:        rt.CleanerRegexes,
		JunkExtensions: rt.JunkExtensions,
		JunkKeywords:   rt.JunkKeywords,
	}

	parsed := parser.ParsePath(rawQ+".mp4", cleanerCfg)

	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()

	var results []metatube.MovieSearchResult
	var err error

	if parsed.Number != "" {
		results, err = h.d.MetaTube.SearchMovieWithFallback(ctx, parsed, "", "", provider)
		if err != nil || len(results) == 0 {
			cleanQ := parsed.CleanedName
			if cleanQ == "" {
				cleanQ = rawQ
			}
			results, err = h.d.MetaTube.SearchMovies(ctx, cleanQ, provider, fallback)
		}
	} else {
		cleanQ := parsed.CleanedName
		if cleanQ == "" {
			cleanQ = rawQ
		}
		results, err = h.d.MetaTube.SearchMovies(ctx, cleanQ, provider, fallback)
	}

	if err != nil || len(results) == 0 {
		msg := "not found"
		if err != nil {
			msg = err.Error()
		}
		writeGatewayError(w, http.StatusNotFound, msg)
		return
	}

	if provider == "" {
		SortSearchHits(results)
	}

	h.d.Store.AddEventLog("gateway", "info",
		fmt.Sprintf("search q=%q -> parsed=%q hits=%d top=%s:%s",
			rawQ, parsed.Number, len(results), results[0].Provider, results[0].ID),
		nil)

	writeJSON(w, http.StatusOK, map[string]any{"data": results})
}

// HandleMovieInfo enriches upstream MovieInfo with metadata sanitization,
// cross-source HD stills backfill, and dynamic signed trailer injection.
func (h *Handler) HandleMovieInfo(w http.ResponseWriter, r *http.Request) {
	provider := strings.TrimSpace(r.PathValue("provider"))
	id := strings.TrimSpace(r.PathValue("id"))
	lazy := r.URL.Query().Get("lazy") != "false"
	if provider == "" || id == "" {
		writeGatewayError(w, http.StatusBadRequest, "provider and id are required")
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()

	rawInfo, err := h.d.MetaTube.GetMovieInfo(ctx, provider, id, lazy)
	if err != nil {
		writeGatewayError(w, http.StatusNotFound, err.Error())
		return
	}

	info := *rawInfo
	info.Actors = append([]string{}, rawInfo.Actors...)
	info.Genres = append([]string{}, rawInfo.Genres...)
	info.PreviewImages = append([]string{}, rawInfo.PreviewImages...)

	rt := h.d.GetSettings()
	canonicalNum := strings.ToUpper(strings.TrimSpace(info.Number))

	// 1. Metadata sanitization
	info.Actors = parser.CleanActors(info.Actors)
	info.Director = parser.CleanDirector(info.Director)
	info.Title = parser.CleanTitle(info.Title, canonicalNum, info.Actors)
	info.Summary = parser.CleanSummary(info.Summary)
	if len(rt.GenreSubstitutions) > 0 {
		var mapped []string
		for _, g := range info.Genres {
			g = strings.TrimSpace(g)
			if g == "" {
				continue
			}
			if rep, ok := rt.GenreSubstitutions[g]; ok {
				if strings.TrimSpace(rep) != "" {
					mapped = append(mapped, strings.TrimSpace(rep))
				}
				continue
			}
			mapped = append(mapped, g)
		}
		info.Genres = mapped
	}

	// 2. Clean placeholder cover URLs & prefer HD cover
	if fsutil.IsPlaceholderImageURL(info.BigCoverURL) {
		info.BigCoverURL = ""
	}
	if fsutil.IsPlaceholderImageURL(info.CoverURL) {
		info.CoverURL = info.BigCoverURL
	}
	if info.BigCoverURL == "" && info.CoverURL != "" {
		info.BigCoverURL = info.CoverURL
	}
	var validStills []string
	for _, u := range info.PreviewImages {
		if !fsutil.IsPlaceholderImageURL(u) {
			validStills = append(validStills, u)
		}
	}
	info.PreviewImages = validStills

	// 3 & 4. Run cross-source HD stills backfill and dynamic trailer resolution IN PARALLEL
	if canonicalNum != "" {
		needStills := len(info.PreviewImages) == 0
		var wg sync.WaitGroup
		var extraStills []string
		var signedTrailer string

		if needStills {
			wg.Add(1)
			go func() {
				defer wg.Done()
				parsed := parser.ParsePath(canonicalNum+".mp4", parser.DefaultCleanerConfig())
				hits, hErr := h.d.MetaTube.SearchMovieWithFallback(ctx, parsed, canonicalNum, "", "")
				if hErr != nil {
					return
				}
				for _, hit := range hits {
					if strings.EqualFold(hit.Provider, info.Provider) && hit.ID == info.ID {
						continue
					}
					if alt, aErr := h.d.MetaTube.GetMovieInfo(ctx, hit.Provider, hit.ID, true); aErr == nil && len(alt.PreviewImages) > 0 {
						for _, u := range alt.PreviewImages {
							if !fsutil.IsPlaceholderImageURL(u) {
								extraStills = append(extraStills, u)
							}
						}
						if len(extraStills) > 0 {
							return
						}
					}
				}
			}()
		}

		wg.Add(1)
		go func() {
			defer wg.Done()
			if cands, tErr := h.d.Trailers.Resolve(ctx, canonicalNum, info.Provider, info.ID, nil); tErr == nil && len(cands) > 0 {
				best := cands[0]
				signedTrailer = h.d.Trailers.BuildDynamicSTRMURL(rt.PublicBaseURL, canonicalNum, best.Provider, best.ID)
			}
		}()

		wg.Wait()
		if len(extraStills) > 0 {
			info.PreviewImages = append(info.PreviewImages, extraStills...)
		}
		if signedTrailer != "" {
			info.PreviewVideoURL = signedTrailer
			info.PreviewVideoHLSURL = ""
		}
	}

	h.d.Store.AddEventLog("gateway", "info",
		fmt.Sprintf("movie %s:%s (%s) enriched: stills=%d trailer=%v",
			info.Provider, info.ID, canonicalNum, len(info.PreviewImages), info.PreviewVideoURL != ""),
		nil)

	writeJSON(w, http.StatusOK, map[string]any{"data": info})
}

func (h *Handler) HandleActorSearch(w http.ResponseWriter, r *http.Request) {
	q := cleanInvisibleText(r.URL.Query().Get("q"))
	if q == "" {
		writeGatewayError(w, http.StatusBadRequest, "q is required")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	hits, err := h.d.MetaTube.SearchActors(ctx, q)
	if err != nil || len(hits) == 0 {
		writeGatewayError(w, http.StatusNotFound, "actor not found")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": hits})
}

func (h *Handler) HandleActorInfo(w http.ResponseWriter, r *http.Request) {
	provider := strings.TrimSpace(r.PathValue("provider"))
	id := strings.TrimSpace(r.PathValue("id"))
	lazy := r.URL.Query().Get("lazy") != "false"
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()

	info, err := h.d.MetaTube.GetActorInfo(ctx, provider, id, lazy)
	if err != nil {
		writeGatewayError(w, http.StatusNotFound, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": info})
}

func (h *Handler) HandleImage(w http.ResponseWriter, r *http.Request) {
	kind := strings.ToLower(strings.TrimSpace(r.PathValue("kind")))
	provider := strings.TrimSpace(r.PathValue("provider"))
	id := strings.TrimSpace(r.PathValue("id"))

	if kind == "primary" && provider != "" && id != "" && h.d.CustomPosterLookup != nil {
		if posterPath := h.d.CustomPosterLookup(provider, id); posterPath != "" {
			if st, statErr := os.Stat(posterPath); statErr == nil && st.Size() > 1024 {
				w.Header().Set("X-MTT-Custom-Poster", "true")
				w.Header().Set("Cache-Control", "no-cache")
				http.ServeFile(w, r, posterPath)
				return
			}
		}
	}

	clone := r.Clone(r.Context())
	clone.URL = &url.URL{
		Path:     fmt.Sprintf("/v1/images/%s/%s/%s", url.PathEscape(kind), url.PathEscape(provider), url.PathEscape(id)),
		RawQuery: r.URL.RawQuery,
	}
	h.d.MetaTube.ProxyHandler("")(w, clone)
}

func (h *Handler) HandleTranslate(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query().Get("q")
	from := strings.TrimSpace(r.URL.Query().Get("from"))
	to := strings.TrimSpace(r.URL.Query().Get("to"))
	reqEngine := strings.TrimSpace(r.URL.Query().Get("engine"))

	if strings.TrimSpace(q) == "" {
		writeGatewayError(w, http.StatusBadRequest, "q is required")
		return
	}
	if from == "" {
		from = "auto"
	}
	rt := *h.d.GetSettings()
	if to == "" {
		to = rt.TranslateTargetLang
		if to == "" {
			to = "zh-CN"
		}
	}
	if !rt.TranslateEnabled && reqEngine != "" {
		rt.TranslatePrimaryEngine = reqEngine
	}

	ctx, cancel := context.WithTimeout(r.Context(), 35*time.Second)
	defer cancel()

	translated, usedEngine, err := h.d.MetaTube.Translate(ctx, q, from, to, &rt, false)
	if err != nil {
		writeGatewayError(w, http.StatusBadGateway, err.Error())
		return
	}
	w.Header().Set("X-MTT-Translate-Engine", usedEngine)
	writeJSON(w, http.StatusOK, map[string]any{
		"data": map[string]any{
			"from":            from,
			"to":              to,
			"translated_text": translated,
		},
	})
}

func (h *Handler) HandleTrailerStream(w http.ResponseWriter, r *http.Request) {
	num := strings.TrimSpace(r.PathValue("number"))
	prov := strings.TrimSpace(r.URL.Query().Get("provider"))
	id := strings.TrimSpace(r.URL.Query().Get("id"))
	sig := strings.TrimSpace(r.URL.Query().Get("sig"))

	authed, _ := h.d.Auth.IsAuthenticated(r)
	sigPayload := "stream|" + strings.ToUpper(num) + "|" + prov + "|" + id
	if !authed && !h.d.Trailers.Verify(sigPayload, sig) {
		http.Error(w, "invalid trailer signature", http.StatusForbidden)
		return
	}
	h.d.Trailers.ServeStream(w, r, num, h.d.GetSettings().PublicBaseURL)
}

func (h *Handler) HandleTrailerSegment(w http.ResponseWriter, r *http.Request) {
	h.d.Trailers.ServeSegment(w, r, h.d.GetSettings().PublicBaseURL)
}

func (h *Handler) HandleMediaServerWebhook(w http.ResponseWriter, r *http.Request) {
	var raw []byte
	ct := strings.ToLower(r.Header.Get("Content-Type"))
	if strings.HasPrefix(ct, "multipart/form-data") {
		if err := r.ParseMultipartForm(4 << 20); err == nil {
			if dataStr := r.FormValue("data"); dataStr != "" {
				raw = []byte(dataStr)
			}
		}
	}
	if len(raw) == 0 {
		raw, _ = io.ReadAll(io.LimitReader(r.Body, 2*1024*1024))
	}
	ev, name := h.d.MediaServer.HandleWebhook(raw)
	h.d.Store.AddEventLog("mediaserver", "info", fmt.Sprintf("webhook received: event=%s item=%s", ev, name), nil)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "event": ev, "item": name})
}

// SortSearchHits ranks exact search hits by metadata/media richness (FANZA > MGS > FC2 > ...).
func SortSearchHits(results []metatube.MovieSearchResult) {
	sort.SliceStable(results, func(i, j int) bool {
		pi := providerRank(results[i].Provider)
		pj := providerRank(results[j].Provider)
		if pi != pj {
			return pi < pj
		}
		return results[i].Score > results[j].Score
	})
}

func providerRank(provider string) int {
	if r, ok := providerPriority[strings.ToUpper(strings.TrimSpace(provider))]; ok {
		return r
	}
	return 99
}

func cleanInvisibleText(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r == '\u200B' || r == '\u200C' || r == '\u200D' || r == '\uFEFF' || unicode.IsControl(r) {
			continue
		}
		if r == '\u3000' {
			r = ' '
		}
		b.WriteRune(r)
	}
	return strings.TrimSpace(b.String())
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeGatewayError(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]any{
		"error": map[string]any{
			"code":    code,
			"message": msg,
		},
	})
}
