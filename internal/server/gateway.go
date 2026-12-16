package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/mtt-project/mtt/internal/fsutil"
	"github.com/mtt-project/mtt/internal/metatube"
	"github.com/mtt-project/mtt/internal/parser"
)

// providerPriority ranks providers with native HD covers, multi-stills, and trailers higher.
var gatewayProviderPriority = map[string]int{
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

func (s *Server) registerGatewayRoutes() {
	// Native MetaTube OpenAPI 3.1.1 compatible enhanced gateway endpoints
	// Point Emby/Jellyfin MetaTube plugin Server to http://<mtt-host>:9300
	gwAuth := s.requireGatewayAuth

	s.mux.HandleFunc("GET /v1/providers", s.handleGatewayProviders)
	s.mux.HandleFunc("GET /v1/movies/search", gwAuth(s.handleGatewayMovieSearch))
	s.mux.HandleFunc("GET /v1/movies/{provider}/{id}", gwAuth(s.handleGatewayMovieInfo))
	s.mux.HandleFunc("GET /v1/actors/search", gwAuth(s.handleGatewayActorSearch))
	s.mux.HandleFunc("GET /v1/actors/{provider}/{id}", gwAuth(s.handleGatewayActorInfo))
	s.mux.HandleFunc("GET /v1/images/{kind}/{provider}/{id}", s.handleGatewayImage)
	s.mux.HandleFunc("GET /v1/translate", gwAuth(s.handleGatewayTranslate))

	// Also support /gateway prefix alias (e.g. http://<mtt-host>:9300/gateway)
	s.mux.HandleFunc("GET /gateway", s.handleGatewayRoot)
	s.mux.HandleFunc("GET /gateway/", s.handleGatewayRoot)
	s.mux.HandleFunc("GET /gateway/v1/providers", s.handleGatewayProviders)
	s.mux.HandleFunc("GET /gateway/v1/movies/search", gwAuth(s.handleGatewayMovieSearch))
	s.mux.HandleFunc("GET /gateway/v1/movies/{provider}/{id}", gwAuth(s.handleGatewayMovieInfo))
	s.mux.HandleFunc("GET /gateway/v1/actors/search", gwAuth(s.handleGatewayActorSearch))
	s.mux.HandleFunc("GET /gateway/v1/actors/{provider}/{id}", gwAuth(s.handleGatewayActorInfo))
	s.mux.HandleFunc("GET /gateway/v1/images/{kind}/{provider}/{id}", s.handleGatewayImage)
	s.mux.HandleFunc("GET /gateway/v1/translate", gwAuth(s.handleGatewayTranslate))
}

// requireGatewayAuth accepts authenticated API Key / Bearer token / Session cookie,
// OR private RFC1918 LAN / loopback requests (for frictionless Emby plugin pairing on local networks).
func (s *Server) requireGatewayAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if ok, _ := s.d.Auth.IsAuthenticated(r); ok {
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

func (s *Server) handleGatewayRoot(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"data": map[string]any{
			"app":     "metatube",
			"version": "mtt-gateway-" + AppVersion,
		},
	})
}

func (s *Server) handleGatewayProviders(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	provs, err := s.d.MetaTube.Providers(ctx)
	if err != nil {
		writeGatewayError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": provs})
}

// handleGatewayMovieSearch cleans filename psoriasis (4k2.me@, [hhd800.com]@, etc.),
// decodes zero-padded FANZA CIDs (juvr00294 -> JUVR-294), filters out fuzzy mismatches
// (like unrelated DUGA entries), and ranks rich HD providers first.
func (s *Server) handleGatewayMovieSearch(w http.ResponseWriter, r *http.Request) {
	rawQ := strings.TrimSpace(r.URL.Query().Get("q"))
	provider := strings.TrimSpace(r.URL.Query().Get("provider"))
	fallback := r.URL.Query().Get("fallback") != "false"
	if rawQ == "" {
		writeGatewayError(w, http.StatusBadRequest, "q parameter is required")
		return
	}

	rt := s.getSettings()
	cleanerCfg := parser.CleanerConfig{
		Words:          rt.CleanerWords,
		Regexes:        rt.CleanerRegexes,
		JunkExtensions: rt.JunkExtensions,
		JunkKeywords:   rt.JunkKeywords,
	}

	// Parse raw query as a virtual filename so psoriasis prefixes, _1_8k parts, and CIDs are cleanly decoded!
	parsed := parser.ParsePath(rawQ+".mp4", cleanerCfg)

	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()

	var results []metatube.MovieSearchResult
	var err error

	if parsed.Number != "" {
		results, err = s.d.MetaTube.SearchMovieWithFallback(ctx, parsed, "", "", provider)
		if err != nil || len(results) == 0 {
			// Fallback to cleaned text search if strict code match yielded nothing
			cleanQ := parsed.CleanedName
			if cleanQ == "" {
				cleanQ = rawQ
			}
			results, err = s.d.MetaTube.SearchMovies(ctx, cleanQ, provider, fallback)
		}
	} else {
		cleanQ := parsed.CleanedName
		if cleanQ == "" {
			cleanQ = rawQ
		}
		results, err = s.d.MetaTube.SearchMovies(ctx, cleanQ, provider, fallback)
	}

	if err != nil || len(results) == 0 {
		msg := "not found"
		if err != nil {
			msg = err.Error()
		}
		writeGatewayError(w, http.StatusNotFound, msg)
		return
	}

	// Sort exact-matched hits by provider richness (FANZA > MGS > JAV321 > JavBus > ...)
	if provider == "" {
		sort.SliceStable(results, func(i, j int) bool {
			pi := gatewayProviderRank(results[i].Provider)
			pj := gatewayProviderRank(results[j].Provider)
			if pi != pj {
				return pi < pj
			}
			return results[i].Score > results[j].Score
		})
	}

	s.d.Store.AddEventLog("gateway", "info",
		fmt.Sprintf("search q=%q -> parsed=%q hits=%d top=%s:%s",
			rawQ, parsed.Number, len(results), results[0].Provider, results[0].ID),
		nil)

	writeJSON(w, http.StatusOK, map[string]any{"data": results})
}

// handleGatewayMovieInfo enriches upstream MovieInfo with:
// 1. Dirty title / actor age / placeholder director sanitization + genre substitutions
// 2. Cross-source HD stills backfill when primary provider lacks preview_images
// 3. Cross-source dynamic HMAC-signed trailer injection (with dead r18.com -> dmm.co.jp auto-rescue!)
func (s *Server) handleGatewayMovieInfo(w http.ResponseWriter, r *http.Request) {
	provider := strings.TrimSpace(r.PathValue("provider"))
	id := strings.TrimSpace(r.PathValue("id"))
	lazy := r.URL.Query().Get("lazy") != "false"
	if provider == "" || id == "" {
		writeGatewayError(w, http.StatusBadRequest, "provider and id are required")
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()

	rawInfo, err := s.d.MetaTube.GetMovieInfo(ctx, provider, id, lazy)
	if err != nil {
		writeGatewayError(w, http.StatusNotFound, err.Error())
		return
	}

	// Clone before mutating so cached upstream copy remains untouched
	info := *rawInfo
	info.Actors = append([]string{}, rawInfo.Actors...)
	info.Genres = append([]string{}, rawInfo.Genres...)
	info.PreviewImages = append([]string{}, rawInfo.PreviewImages...)

	rt := s.getSettings()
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

	// 3. Cross-source HD stills backfill if primary returned 0 stills
	if len(info.PreviewImages) == 0 && canonicalNum != "" {
		parsed := parser.ParsePath(canonicalNum+".mp4", parser.DefaultCleanerConfig())
		if hits, hErr := s.d.MetaTube.SearchMovieWithFallback(ctx, parsed, canonicalNum, "", ""); hErr == nil {
			for _, h := range hits {
				if strings.EqualFold(h.Provider, info.Provider) && h.ID == info.ID {
					continue
				}
				if alt, aErr := s.d.MetaTube.GetMovieInfo(ctx, h.Provider, h.ID, true); aErr == nil && len(alt.PreviewImages) > 0 {
					for _, u := range alt.PreviewImages {
						if !fsutil.IsPlaceholderImageURL(u) {
							info.PreviewImages = append(info.PreviewImages, u)
						}
					}
					if len(info.PreviewImages) > 0 {
						break
					}
				}
			}
		}
	}

	// 4. Cross-source dynamic signed trailer injection (auto-rescues missing or dead r18.com trailers!)
	if canonicalNum != "" {
		if cands, tErr := s.d.Trailers.Resolve(ctx, canonicalNum, info.Provider, info.ID, nil); tErr == nil && len(cands) > 0 {
			best := cands[0]
			signedURL := s.d.Trailers.BuildDynamicSTRMURL(rt.PublicBaseURL, canonicalNum, best.Provider, best.ID)
			info.PreviewVideoURL = signedURL
			info.PreviewVideoHLSURL = ""
		}
	}

	s.d.Store.AddEventLog("gateway", "info",
		fmt.Sprintf("movie %s:%s (%s) enriched: stills=%d trailer=%v",
			info.Provider, info.ID, canonicalNum, len(info.PreviewImages), info.PreviewVideoURL != ""),
		nil)

	writeJSON(w, http.StatusOK, map[string]any{"data": info})
}

func (s *Server) handleGatewayActorSearch(w http.ResponseWriter, r *http.Request) {
	q := cleanInvisibleText(r.URL.Query().Get("q"))
	if q == "" {
		writeGatewayError(w, http.StatusBadRequest, "q is required")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	hits, err := s.d.MetaTube.SearchActors(ctx, q)
	if err != nil || len(hits) == 0 {
		writeGatewayError(w, http.StatusNotFound, "actor not found")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": hits})
}

func (s *Server) handleGatewayActorInfo(w http.ResponseWriter, r *http.Request) {
	provider := strings.TrimSpace(r.PathValue("provider"))
	id := strings.TrimSpace(r.PathValue("id"))
	lazy := r.URL.Query().Get("lazy") != "false"
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()

	// Forward cleanly to upstream /v1/actors/{provider}/{id}
	info, err := s.d.MetaTube.GetActorInfo(ctx, provider, id, lazy)
	if err != nil {
		writeGatewayError(w, http.StatusNotFound, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": info})
}

// handleGatewayImage serves custom user-cropped posters from mtt DB when available,
// otherwise transparently proxies & disk-caches images from upstream metatube-server.
func (s *Server) handleGatewayImage(w http.ResponseWriter, r *http.Request) {
	kind := strings.ToLower(strings.TrimSpace(r.PathValue("kind")))
	provider := strings.TrimSpace(r.PathValue("provider"))
	id := strings.TrimSpace(r.PathValue("id"))

	// If the user customized/cropped poster.jpg in mtt Crop Studio, serve it directly to Emby!
	if kind == "primary" && provider != "" && id != "" {
		if m, err := s.d.Store.FindMediaByProviderID(provider, id); err == nil && m != nil && m.CropPos >= 0 && m.PosterPath != "" {
			if st, statErr := os.Stat(m.PosterPath); statErr == nil && st.Size() > 1024 {
				w.Header().Set("X-MTT-Custom-Poster", "true")
				w.Header().Set("Cache-Control", "no-cache")
				http.ServeFile(w, r, m.PosterPath)
				return
			}
		}
	}

	// Normalize /gateway/v1/images/... -> /v1/images/... before passing to disk-cached proxy
	clone := r.Clone(r.Context())
	clone.URL = &url.URL{
		Path:     fmt.Sprintf("/v1/images/%s/%s/%s", url.PathEscape(kind), url.PathEscape(provider), url.PathEscape(id)),
		RawQuery: r.URL.RawQuery,
	}
	s.d.MetaTube.ProxyHandler("")(w, clone)
}

// handleGatewayTranslate intercepts Emby MetaTube plugin translation requests and routes them
// through mtt's SQLite translation_cache + singleflight + dual-engine fallback + thinking-tag stripper!
func (s *Server) handleGatewayTranslate(w http.ResponseWriter, r *http.Request) {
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
	rt := *s.getSettings()
	if to == "" {
		to = rt.TranslateTargetLang
		if to == "" {
			to = "zh-CN"
		}
	}
	// If user hasn't enabled a dedicated engine in mtt, respect Emby plugin's requested engine while still caching!
	if !rt.TranslateEnabled && reqEngine != "" {
		rt.TranslatePrimaryEngine = reqEngine
	}

	ctx, cancel := context.WithTimeout(r.Context(), 35*time.Second)
	defer cancel()

	translated, usedEngine, err := s.d.MetaTube.Translate(ctx, q, from, to, &rt, false)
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

func gatewayProviderRank(provider string) int {
	if r, ok := gatewayProviderPriority[strings.ToUpper(strings.TrimSpace(provider))]; ok {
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

func writeGatewayError(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"error": map[string]any{
			"code":    code,
			"message": msg,
		},
	})
}
