package liteserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mtt-project/mtt/internal/config"
	"github.com/mtt-project/mtt/internal/db"
	"github.com/mtt-project/mtt/internal/gateway"
	mediaserver "github.com/mtt-project/mtt/internal/integration/media_server"
	"github.com/mtt-project/mtt/internal/metatube"
	"github.com/mtt-project/mtt/internal/parser"
	"github.com/mtt-project/mtt/internal/trailer"
)

const AppVersion = gateway.AppVersion

type Deps struct {
	Bootstrap   *config.Bootstrap
	Store       *db.Store
	Auth        *gateway.AuthManager
	MetaTube    *metatube.Client
	Resilience  *metatube.ResilienceManager
	Trailers    *trailer.Service
	MediaServer *mediaserver.Service

	SettingsMu  *sync.RWMutex
	Settings    **config.RuntimeSettings
	SaveRuntime func(*config.RuntimeSettings) error
}

// Server provides a strictly separated dual-listener architecture for mtt Lite:
//  1. GatewayHandler() on MTT_LISTEN (default :9300): pure headless Emby/MetaTube backend,
//     trailer streaming proxy, and webhook receiver — ZERO WebUI HTML or admin routes exposed.
//  2. WebUIHandler() on optional MTT_WEBUI_LISTEN (e.g. :9301): lightweight 3-page management
//     UI + admin API, enabled only when the admin port is configured / mapped.
type Server struct {
	d          Deps
	gw         *gateway.Handler
	gatewayMux *http.ServeMux
	webuiMux   *http.ServeMux
}

func New(d Deps) *Server {
	s := &Server{
		d:          d,
		gatewayMux: http.NewServeMux(),
		webuiMux:   http.NewServeMux(),
	}
	s.gw = gateway.New(gateway.Deps{
		Edition:     "lite",
		Store:       d.Store,
		Auth:        d.Auth,
		MetaTube:    d.MetaTube,
		Trailers:    d.Trailers,
		MediaServer: d.MediaServer,
		GetSettings: s.getSettings,
	})
	s.registerGatewayOnlyRoutes()
	s.registerWebUIRoutes()
	return s
}

func (s *Server) GatewayHandler() http.Handler {
	return recoverMiddleware(s.gatewayMux)
}

func (s *Server) WebUIHandler() http.Handler {
	return recoverMiddleware(s.webuiMux)
}

func (s *Server) getSettings() *config.RuntimeSettings {
	s.d.SettingsMu.RLock()
	defer s.d.SettingsMu.RUnlock()
	return *s.d.Settings
}

func (s *Server) registerGatewayOnlyRoutes() {
	s.gw.RegisterCoreRoutes(s.gatewayMux)

	// Root on gateway port NEVER serves WebUI HTML:
	// - GET /?redirect=Provider:ID redirects to upstream movie homepage (for Emby external links)
	// - GET / returns clean JSON metadata matching MetaTube root probe
	// - Anything else returns 404 JSON
	s.gatewayMux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if s.gw.TryHandleRootRedirect(w, r) {
			return
		}
		if r.URL.Path == "/" && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
			s.gw.HandleGatewayRoot(w, r)
			return
		}
		writeError(w, http.StatusNotFound, "not found (mtt-lite gateway port does not serve webui)")
	})
}

func (s *Server) registerWebUIRoutes() {
	// Health & Auth
	s.webuiMux.HandleFunc("GET /healthz", s.gw.HandleHealthz)
	s.webuiMux.HandleFunc("GET /api/v1/auth/status", s.handleAuthStatus)
	s.webuiMux.HandleFunc("POST /api/v1/auth/setup", s.handleAuthSetup)
	s.webuiMux.HandleFunc("POST /api/v1/auth/login", s.handleAuthLogin)
	s.webuiMux.HandleFunc("POST /api/v1/auth/logout", s.handleAuthLogout)

	auth := s.gw.RequireAuth

	s.webuiMux.HandleFunc("POST /api/v1/auth/rotate-key", auth(s.handleRotateAPIKey))
	s.webuiMux.HandleFunc("GET /api/v1/meta/health", auth(s.handleMetaHealth))

	// Settings & Connection Tests
	s.webuiMux.HandleFunc("GET /api/v1/settings", auth(s.handleGetSettings))
	s.webuiMux.HandleFunc("PUT /api/v1/settings", auth(s.handlePutSettings))
	s.webuiMux.HandleFunc("POST /api/v1/settings/test-metatube", auth(s.handleTestMetaTube))
	s.webuiMux.HandleFunc("POST /api/v1/settings/test-mediaserver", auth(s.handleTestMediaServer))

	// Tools: Filename cleaner + live search test, trailer resolver/cooldowns, Emby enrich & trailers
	s.webuiMux.HandleFunc("POST /api/v1/cleaner/test", auth(s.handleCleanerTest))
	s.webuiMux.HandleFunc("GET /api/v1/trailers/resolve/{number}", auth(s.handleTrailerResolve))
	s.webuiMux.HandleFunc("GET /api/v1/trailers/cooldowns", auth(s.handleGetCooldowns))
	s.webuiMux.HandleFunc("DELETE /api/v1/trailers/cooldowns", auth(s.handleClearCooldowns))

	s.webuiMux.HandleFunc("POST /api/v1/mediaserver/refresh", auth(s.handleMediaServerRefresh))
	s.webuiMux.HandleFunc("POST /api/v1/mediaserver/enrich", auth(s.handleMediaServerEnrich))
	s.webuiMux.HandleFunc("POST /api/v1/mediaserver/trailers/generate", auth(s.handleMediaServerGenerateTrailers))
	s.webuiMux.HandleFunc("POST /api/v1/mediaserver/actors/backfill", auth(s.handleActorBackfill))

	// Cache, DB Backup & Logs
	s.webuiMux.HandleFunc("GET /api/v1/cache/domains", auth(s.handleCacheDomains))
	s.webuiMux.HandleFunc("DELETE /api/v1/cache/domains/{domain}", auth(s.handleClearCacheDomain))
	s.webuiMux.HandleFunc("POST /api/v1/db/backup", auth(s.handleDBBackup))
	s.webuiMux.HandleFunc("GET /api/v1/logs", auth(s.handleListLogs))
	s.webuiMux.HandleFunc("GET /api/v1/logs/export", auth(s.handleExportSanitizedLogs))

	// Embedded 3-page Lite SPA
	s.webuiMux.Handle("/", liteSPAHandler())
}

func recoverMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				writeError(w, http.StatusInternalServerError, fmt.Sprintf("internal error: %v", rec))
			}
		}()
		next.ServeHTTP(w, r)
	})
}

// ---------- Auth Handlers ----------

func (s *Server) handleAuthStatus(w http.ResponseWriter, r *http.Request) {
	ok, user := s.d.Auth.IsAuthenticated(r)
	resp := map[string]any{
		"needs_setup":   s.d.Auth.NeedsSetup(),
		"authenticated": ok,
		"username":      user,
		"auth_disabled": s.d.Bootstrap.AuthDisabled,
		"edition":       "lite",
		"version":       AppVersion,
		"gateway_addr":  s.d.Bootstrap.ListenAddr,
		"webui_addr":    s.d.Bootstrap.WebUIListenAddr,
	}
	if ok {
		resp["api_key"] = s.d.Auth.APIKey()
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleAuthSetup(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	apiKey, err := s.d.Auth.Setup(body.Username, body.Password)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.d.Auth.IssueSessionCookie(w, r, body.Username)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "username": body.Username, "api_key": apiKey})
}

func (s *Server) handleAuthLogin(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if !s.d.Auth.VerifyPassword(body.Username, body.Password) {
		writeError(w, http.StatusUnauthorized, "用户名或密码错误")
		return
	}
	s.d.Auth.IssueSessionCookie(w, r, body.Username)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "username": body.Username, "api_key": s.d.Auth.APIKey()})
}

func (s *Server) handleAuthLogout(w http.ResponseWriter, _ *http.Request) {
	s.d.Auth.ClearSessionCookie(w)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleRotateAPIKey(w http.ResponseWriter, _ *http.Request) {
	key, err := s.d.Auth.RotateAPIKey()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"api_key": key})
}

// ---------- Health & Overview ----------

func (s *Server) handleMetaHealth(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()
	rt := s.getSettings()
	forceRefresh := r.URL.Query().Get("refresh") == "1" || r.URL.Query().Get("refresh") == "true"

	mtOK := false
	var mtInfo any
	var provs any
	var msSummary *mediaserver.LibrarySummary

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		if info, err := s.d.MetaTube.Health(ctx); err == nil {
			mtOK = true
			mtInfo = info
			if p, pErr := s.d.MetaTube.Providers(ctx); pErr == nil {
				provs = p
			}
		} else {
			mtInfo = err.Error()
		}
	}()
	go func() {
		defer wg.Done()
		msSummary = s.d.MediaServer.GetLibrarySummary(ctx, forceRefresh)
	}()
	wg.Wait()

	msOK := msSummary != nil && msSummary.Connected
	var msInfo any = "未配置"
	if msSummary != nil {
		if msSummary.Connected {
			msInfo = map[string]any{
				"ServerName": msSummary.ServerName,
				"Version":    msSummary.Version,
			}
		} else if msSummary.Error != "" {
			msInfo = msSummary.Error
		}
	}

	since24h := time.Now().Add(-24 * time.Hour)
	writeJSON(w, http.StatusOK, map[string]any{
		"edition":                "lite",
		"version":                AppVersion,
		"gateway_addr":           s.d.Bootstrap.ListenAddr,
		"webui_addr":             s.d.Bootstrap.WebUIListenAddr,
		"public_base_url":        rt.PublicBaseURL,
		"metatube_ok":            mtOK,
		"metatube_info":          mtInfo,
		"providers":              provs,
		"mediaserver_type":       rt.MediaServerType,
		"mediaserver_ok":         msOK,
		"mediaserver_info":       msInfo,
		"mediaserver":            msSummary,
		"translation_cache":      s.d.Store.CountTranslationCache(),
		"trailer_cooldowns":      s.d.Trailers.CooldownSnapshot(),
		"gateway_events_24h":     s.d.Store.CountEventLogsSince("gateway", since24h),
		"mediaserver_events_24h": s.d.Store.CountEventLogsSince("mediaserver", since24h),
		"cache_domains":          s.d.Resilience.Stats(s.d.Store.CountTranslationCache(), 0),
	})
}

// ---------- Settings ----------

func (s *Server) handleGetSettings(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.getSettings())
}

func (s *Server) handlePutSettings(w http.ResponseWriter, r *http.Request) {
	var next config.RuntimeSettings
	if err := decodeJSON(r, &next); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.d.SaveRuntime(&next); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.d.SettingsMu.Lock()
	*s.d.Settings = &next
	s.d.SettingsMu.Unlock()

	s.d.MetaTube.Reconfigure(next.MetaTubeURL, next.MetaTubeToken, next.ProxyURL)
	s.d.Trailers.ApplySettings(&next)
	s.d.Store.AddEventLog("settings", "info", "runtime settings updated (lite)", nil)

	writeJSON(w, http.StatusOK, &next)
}

func (s *Server) handleTestMetaTube(w http.ResponseWriter, r *http.Request) {
	var body struct {
		URL      string `json:"url"`
		Token    string `json:"token"`
		ProxyURL string `json:"proxy_url"`
	}
	_ = decodeJSON(r, &body)
	rt := s.getSettings()
	if body.URL == "" {
		body.URL = rt.MetaTubeURL
	}
	if body.Token == "" {
		body.Token = rt.MetaTubeToken
	}
	if body.ProxyURL == "" {
		body.ProxyURL = rt.ProxyURL
	}
	tmpClient := metatube.NewClient(body.URL, body.Token, body.ProxyURL, s.d.Store, s.d.Resilience)
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	info, err := tmpClient.Health(ctx)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	provs, _ := tmpClient.Providers(ctx)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "info": info, "providers": provs})
}

func (s *Server) handleTestMediaServer(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()
	info, err := s.d.MediaServer.TestConnection(ctx)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "info": info})
}

// ---------- Tools ----------

func (s *Server) handleCleanerTest(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Filename       string   `json:"filename"`
		Words          []string `json:"words"`
		Regexes        []string `json:"regexes"`
		LiveSearch     bool     `json:"live_search"`
		ResolveTrailer bool     `json:"resolve_trailer"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	rt := s.getSettings()
	words := body.Words
	if words == nil {
		words = rt.CleanerWords
	}
	regexes := body.Regexes
	if regexes == nil {
		regexes = rt.CleanerRegexes
	}
	parsed := parser.ParsePath(body.Filename, parser.CleanerConfig{
		Words:          words,
		Regexes:        regexes,
		JunkExtensions: rt.JunkExtensions,
		JunkKeywords:   rt.JunkKeywords,
	})
	resp := map[string]any{
		"parsed": parsed,
	}
	if body.LiveSearch && parsed.Number != "" {
		ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
		defer cancel()
		hits, err := s.d.MetaTube.SearchMovieWithFallback(ctx, parsed, "", "", "")
		if err != nil {
			resp["search_error"] = err.Error()
		} else {
			gateway.SortSearchHits(hits)
			if len(hits) > 5 {
				hits = hits[:5]
			}
			resp["hits"] = hits
			if body.ResolveTrailer && len(hits) > 0 {
				if cands, tErr := s.d.Trailers.Resolve(ctx, parsed.Number, hits[0].Provider, hits[0].ID, nil); tErr == nil && len(cands) > 0 {
					resp["trailer_candidates"] = cands
					resp["signed_stream_url"] = s.d.Trailers.BuildDynamicSTRMURL(rt.PublicBaseURL, parsed.Number, cands[0].Provider, cands[0].ID)
				}
			}
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleTrailerResolve(w http.ResponseWriter, r *http.Request) {
	num := strings.TrimSpace(r.PathValue("number"))
	prov := r.URL.Query().Get("provider")
	id := r.URL.Query().Get("id")
	cands, err := s.d.Trailers.Resolve(r.Context(), num, prov, id, nil)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	rt := s.getSettings()
	var signedURL string
	if len(cands) > 0 {
		signedURL = s.d.Trailers.BuildDynamicSTRMURL(rt.PublicBaseURL, num, cands[0].Provider, cands[0].ID)
	}
	writeJSON(w, http.StatusOK, map[string]any{"candidates": cands, "signed_stream_url": signedURL})
}

func (s *Server) handleGetCooldowns(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.d.Trailers.CooldownSnapshot())
}

func (s *Server) handleClearCooldowns(w http.ResponseWriter, _ *http.Request) {
	s.d.Trailers.ClearCooldowns()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleMediaServerRefresh(w http.ResponseWriter, r *http.Request) {
	if err := s.d.MediaServer.RefreshNow(r.Context(), nil); err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleMediaServerGenerateTrailers(w http.ResponseWriter, r *http.Request) {
	ran, err := s.d.MediaServer.TriggerGenerateTrailersAndScan(r.Context())
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"triggered": ran})
}

func (s *Server) handleActorBackfill(w http.ResponseWriter, r *http.Request) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	res, err := s.d.MediaServer.BackfillMissingActorAvatars(r.Context(), limit)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleDBBackup(w http.ResponseWriter, _ *http.Request) {
	rt := s.getSettings()
	p, err := s.d.Store.BackupNow("manual", rt.BackupRetentionCount)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	var sz int64
	if fi, err := os.Stat(p); err == nil {
		sz = fi.Size()
	}
	writeJSON(w, http.StatusOK, map[string]any{"path": filepath.Base(p), "size_bytes": sz})
}

func (s *Server) handleMediaServerEnrich(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ItemID    string `json:"item_id"`
		MaxStills int    `json:"max_stills"`
		Limit     int    `json:"limit"`
		Force     bool   `json:"force"`
	}
	_ = decodeJSON(r, &body)
	if body.MaxStills <= 0 {
		body.MaxStills = 8
	}
	if strings.TrimSpace(body.ItemID) != "" {
		uploaded, err := s.d.MediaServer.EnrichItemStills(r.Context(), strings.TrimSpace(body.ItemID), body.MaxStills, body.Force)
		if err != nil {
			writeError(w, http.StatusBadGateway, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"item_id": body.ItemID, "stills_uploaded": uploaded})
		return
	}
	res, err := s.d.MediaServer.EnrichLibraryStills(r.Context(), body.MaxStills, body.Limit, body.Force)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// ---------- Cache & Logs ----------

func (s *Server) handleCacheDomains(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"domains":           s.d.Resilience.Stats(s.d.Store.CountTranslationCache(), 0),
		"translation_cache": s.d.Store.CountTranslationCache(),
		"trailer_cooldowns": s.d.Trailers.CooldownSnapshot(),
	})
}

func (s *Server) handleClearCacheDomain(w http.ResponseWriter, r *http.Request) {
	dom := strings.ToLower(strings.TrimSpace(r.PathValue("domain")))
	var cleared int64
	if dom == "translations" || dom == "translation" || dom == "all" {
		if n, err := s.d.Store.ClearTranslationCache(); err == nil {
			cleared += n
		}
	}
	if dom != "translations" && dom != "translation" {
		cleared += s.d.Resilience.ClearDomain(dom)
	}
	if dom == "trailers" || dom == "all" {
		s.d.Trailers.ClearCooldowns()
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "domain": dom, "cleared": cleared})
}

func (s *Server) handleListLogs(w http.ResponseWriter, r *http.Request) {
	mod := r.URL.Query().Get("module")
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	logs, err := s.d.Store.ListEventLogs(mod, limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if logs == nil {
		logs = []db.EventLog{}
	}
	writeJSON(w, http.StatusOK, logs)
}

func (s *Server) handleExportSanitizedLogs(w http.ResponseWriter, r *http.Request) {
	mod := r.URL.Query().Get("module")
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 || limit > 2000 {
		limit = 500
	}
	logs, err := s.d.Store.ListEventLogs(mod, limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("# mtt-lite Diagnostic Export (version=%s, exported=%s)\n", AppVersion, time.Now().Format(time.RFC3339)))
	sb.WriteString("# Secrets, API keys, tokens, passwords, IPs, and private hosts have been redacted.\n\n")
	for _, l := range logs {
		sb.WriteString(fmt.Sprintf("%s [%s] [%s] %s %s\n",
			l.CreatedAt.Format(time.RFC3339), strings.ToUpper(l.Level), l.Module, l.Message, l.MetaJSON))
	}
	sanitized := gateway.SanitizeDiagnosticText(sb.String(), s.getSettings(), s.d.Auth.APIKey())
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="mtt-lite-logs-%s.txt"`, time.Now().Format("20060102-150405")))
	_, _ = w.Write([]byte(sanitized))
}

// ---------- Helpers ----------

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]any{"error": msg})
}

func decodeJSON(r *http.Request, dst any) error {
	if r.Body == nil {
		return errors.New("empty request body")
	}
	defer r.Body.Close()
	return json.NewDecoder(io.LimitReader(r.Body, 4*1024*1024)).Decode(dst)
}
