package server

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

	"github.com/mtt-project/mtt/internal/audit"
	"github.com/mtt-project/mtt/internal/config"
	"github.com/mtt-project/mtt/internal/crop"
	"github.com/mtt-project/mtt/internal/db"
	"github.com/mtt-project/mtt/internal/fsutil"
	"github.com/mtt-project/mtt/internal/gateway"
	mediaserver "github.com/mtt-project/mtt/internal/integration/media_server"
	"github.com/mtt-project/mtt/internal/integration/notify"
	"github.com/mtt-project/mtt/internal/integration/qbittorrent"
	"github.com/mtt-project/mtt/internal/metatube"
	"github.com/mtt-project/mtt/internal/organizer"
	"github.com/mtt-project/mtt/internal/parser"
	"github.com/mtt-project/mtt/internal/preview"
	"github.com/mtt-project/mtt/internal/scheduler"
	"github.com/mtt-project/mtt/internal/stats"
	"github.com/mtt-project/mtt/internal/subtitle"
	"github.com/mtt-project/mtt/internal/trailer"
	"github.com/mtt-project/mtt/internal/trash"
	"github.com/mtt-project/mtt/internal/washer"
	"github.com/mtt-project/mtt/internal/watcher"
)

const AppVersion = gateway.AppVersion

type Deps struct {
	Bootstrap   *config.Bootstrap
	Store       *db.Store
	Auth        *AuthManager
	MetaTube    *metatube.Client
	Resilience  *metatube.ResilienceManager
	Trailers    *trailer.Service
	Organizer   *organizer.Service
	Trash       *trash.Service
	Washer      *washer.Service
	Scheduler   *scheduler.Scheduler
	EventBus    *scheduler.EventBus
	Watcher     *watcher.Service
	Crop        *crop.Service
	Subtitle    *subtitle.Service
	Preview     *preview.Service
	QB          *qbittorrent.Service
	MediaServer *mediaserver.Service
	Notify      *notify.Dispatcher
	Audit       *audit.Service

	SettingsMu  *sync.RWMutex
	Settings    **config.RuntimeSettings
	SaveRuntime func(*config.RuntimeSettings) error
}

type Server struct {
	d   Deps
	gw  *gateway.Handler
	mux *http.ServeMux
}

func New(d Deps) *Server {
	s := &Server{d: d, mux: http.NewServeMux()}
	s.initGateway()
	s.registerRoutes()
	return s
}

func (s *Server) Handler() http.Handler {
	return s.corsAndRecover(s.mux)
}

func (s *Server) getSettings() *config.RuntimeSettings {
	s.d.SettingsMu.RLock()
	defer s.d.SettingsMu.RUnlock()
	return *s.d.Settings
}

func (s *Server) registerRoutes() {
	// --- Unauthenticated public routes ---
	s.mux.HandleFunc("GET /healthz", s.gw.HandleHealthz)
	s.mux.HandleFunc("GET /api/v1/auth/status", s.handleAuthStatus)
	s.mux.HandleFunc("POST /api/v1/auth/setup", s.handleAuthSetup)
	s.mux.HandleFunc("POST /api/v1/auth/login", s.handleAuthLogin)
	s.mux.HandleFunc("POST /api/v1/auth/logout", s.handleAuthLogout)

	// --- HMAC-verified trailer endpoints (Emby/Jellyfin .strm native access) ---
	s.gw.RegisterTrailerRoutes(s.mux)

	// --- Authenticated API routes ---
	auth := s.requireAuth

	// Meta & Dashboard
	s.mux.HandleFunc("GET /api/v1/meta/health", auth(s.handleMetaHealth))
	s.mux.HandleFunc("GET /api/v1/stats/overview", auth(s.handleStatsOverview))
	s.mux.HandleFunc("GET /api/v1/events/stream", auth(s.handleSSEStream))

	// Auth API Key rotation
	s.mux.HandleFunc("POST /api/v1/auth/rotate-key", auth(s.handleRotateAPIKey))

	// Settings & Connection Tests
	s.mux.HandleFunc("GET /api/v1/settings", auth(s.handleGetSettings))
	s.mux.HandleFunc("PUT /api/v1/settings", auth(s.handlePutSettings))
	s.mux.HandleFunc("POST /api/v1/settings/test-metatube", auth(s.handleTestMetaTube))
	s.mux.HandleFunc("POST /api/v1/settings/test-mediaserver", auth(s.handleTestMediaServer))
	s.mux.HandleFunc("POST /api/v1/settings/test-qb", auth(s.handleTestQB))
	s.mux.HandleFunc("POST /api/v1/settings/test-notify", auth(s.handleTestNotify))

	// Libraries & Cleaner Tester
	s.mux.HandleFunc("GET /api/v1/libraries", auth(s.handleListLibraries))
	s.mux.HandleFunc("POST /api/v1/libraries", auth(s.handleCreateLibrary))
	s.mux.HandleFunc("PUT /api/v1/libraries/{id}", auth(s.handleUpdateLibrary))
	s.mux.HandleFunc("DELETE /api/v1/libraries/{id}", auth(s.handleDeleteLibrary))
	s.mux.HandleFunc("POST /api/v1/libraries/{id}/scan", auth(s.handleScanLibrary))
	s.mux.HandleFunc("POST /api/v1/cleaner/test", auth(s.handleCleanerTest))

	// Tasks
	s.mux.HandleFunc("GET /api/v1/tasks", auth(s.handleListTasks))
	s.mux.HandleFunc("GET /api/v1/tasks/{id}", auth(s.handleGetTask))
	s.mux.HandleFunc("POST /api/v1/tasks/enqueue", auth(s.handleEnqueueTask))
	s.mux.HandleFunc("POST /api/v1/tasks/cancel", auth(s.handleCancelTasks))
	s.mux.HandleFunc("POST /api/v1/tasks/{id}/retry", auth(s.handleRetryTask))

	// Media, Stills Gallery, Crop Studio, Retranslate, Backfill, Preview Sheet
	s.mux.HandleFunc("GET /api/v1/media", auth(s.handleListMedia))
	s.mux.HandleFunc("GET /api/v1/media/{id}", auth(s.handleGetMedia))
	s.mux.HandleFunc("DELETE /api/v1/media/{id}", auth(s.handleDeleteMedia))
	s.mux.HandleFunc("GET /api/v1/media/{id}/image/{kind}", auth(s.handleMediaImage))
	s.mux.HandleFunc("GET /api/v1/media/{id}/stills", auth(s.handleListStills))
	s.mux.HandleFunc("GET /api/v1/media/{id}/still/{name}", auth(s.handleMediaStillFile))
	s.mux.HandleFunc("GET /api/v1/media/{id}/crop/preview", auth(s.handleCropPreview))
	s.mux.HandleFunc("POST /api/v1/media/{id}/crop/apply", auth(s.handleCropApply))
	s.mux.HandleFunc("POST /api/v1/media/{id}/crop/still", auth(s.handleCropStill))
	s.mux.HandleFunc("POST /api/v1/media/{id}/crop/upload", auth(s.handleCropUpload))
	s.mux.HandleFunc("POST /api/v1/media/{id}/retranslate", auth(s.handleRetranslate))
	s.mux.HandleFunc("POST /api/v1/media/{id}/backfill", auth(s.handleBackfill))
	s.mux.HandleFunc("GET /api/v1/media/{id}/preview-sheet", auth(s.handlePreviewSheet))

	// Trailer admin routes
	s.mux.HandleFunc("GET /api/v1/trailers/resolve/{number}", auth(s.handleTrailerResolve))
	s.mux.HandleFunc("GET /api/v1/trailers/cooldowns", auth(s.handleGetCooldowns))
	s.mux.HandleFunc("DELETE /api/v1/trailers/cooldowns", auth(s.handleClearCooldowns))

	// Wash & Trash
	s.mux.HandleFunc("POST /api/v1/wash/plan", auth(s.handleWashPlan))
	s.mux.HandleFunc("POST /api/v1/wash/apply", auth(s.handleWashApply))
	s.mux.HandleFunc("GET /api/v1/trash", auth(s.handleListTrash))
	s.mux.HandleFunc("POST /api/v1/trash/{id}/restore", auth(s.handleRestoreTrash))
	s.mux.HandleFunc("DELETE /api/v1/trash/{id}", auth(s.handleDeleteTrash))
	s.mux.HandleFunc("POST /api/v1/trash/purge", auth(s.handlePurgeTrash))

	// Subtitles
	s.mux.HandleFunc("POST /api/v1/subtitles/sync", auth(s.handleSyncSubtitles))
	s.mux.HandleFunc("GET /api/v1/subtitles/search", auth(s.handleSearchSubtitles))
	s.mux.HandleFunc("POST /api/v1/subtitles/apply", auth(s.handleApplySubtitle))

	// Integrations & Bridge
	s.mux.HandleFunc("POST /api/v1/webhooks/qbittorrent", auth(s.handleQBWebhook))
	s.mux.HandleFunc("POST /api/v1/qbittorrent/poll", auth(s.handleQBPoll))
	s.mux.HandleFunc("POST /api/v1/webhooks/mediaserver", auth(s.gw.HandleMediaServerWebhook))
	s.mux.HandleFunc("POST /api/v1/mediaserver/refresh", auth(s.handleMediaServerRefresh))
	s.mux.HandleFunc("POST /api/v1/mediaserver/actors/backfill", auth(s.handleActorBackfill))
	s.mux.HandleFunc("POST /api/v1/mediaserver/enrich", auth(s.handleMediaServerEnrich))
	s.mux.HandleFunc("POST /api/v1/mediaserver/trailers/generate", auth(s.handleMediaServerGenerateTrailers))
	s.mux.HandleFunc("POST /api/v1/gateway/diagnose", auth(s.handleGatewayDiagnose))
	s.mux.HandleFunc("GET /api/v1/bridge/check", auth(s.handleBridgeCheck))

	// Audit, 5-Domain Cache, Logs & Sanitized Export, DB Backup
	s.mux.HandleFunc("POST /api/v1/audit/scan", auth(s.handleAuditScan))
	s.mux.HandleFunc("GET /api/v1/audit/issues", auth(s.handleListAuditIssues))
	s.mux.HandleFunc("POST /api/v1/audit/issues/{id}/fix", auth(s.handleFixAuditIssue))
	s.mux.HandleFunc("POST /api/v1/audit/issues/{id}/ignore", auth(s.handleIgnoreAuditIssue))
	s.mux.HandleFunc("GET /api/v1/cache/domains", auth(s.handleCacheDomains))
	s.mux.HandleFunc("DELETE /api/v1/cache/domains/{domain}", auth(s.handleClearCacheDomain))
	s.mux.HandleFunc("GET /api/v1/logs", auth(s.handleListLogs))
	s.mux.HandleFunc("GET /api/v1/logs/export", auth(s.handleExportSanitizedLogs))
	s.mux.HandleFunc("POST /api/v1/db/backup", auth(s.handleDBBackup))

	// Disk-cached MetaTube image proxy (authenticated)
	proxyFn := s.d.MetaTube.ProxyHandler("/proxy/metatube")
	s.mux.HandleFunc("/proxy/metatube/", auth(proxyFn))

	// MetaTube-compatible enhanced gateway (/v1/* and /gateway/v1/*) for Emby/Jellyfin MetaTube plugins
	s.registerGatewayRoutes()

	// Emby-compatible scan relay (/emby/*) for SYMEDIA / MoviePilot / AutoSymlink STRM pipelines
	s.registerEmbyRelayRoutes()

	// Embedded WebUI SPA fallback (with JSON content negotiation & ?redirect=Provider:ID for MetaTube Emby links)
	spa := spaHandler()
	s.mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if s.gw.TryHandleRootRedirect(w, r) {
			return
		}
		if r.URL.Path == "/" && r.Method == http.MethodGet {
			accept := strings.ToLower(r.Header.Get("Accept"))
			ua := strings.ToLower(r.Header.Get("User-Agent"))
			if (strings.Contains(accept, "application/json") && !strings.Contains(accept, "text/html")) ||
				strings.Contains(ua, "emby") || strings.Contains(ua, "jellyfin") || strings.Contains(ua, "metatube") {
				s.gw.HandleGatewayRoot(w, r)
				return
			}
		}
		spa.ServeHTTP(w, r)
	})
}

func (s *Server) requireAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ok, _ := s.d.Auth.IsAuthenticated(r)
		if !ok {
			writeError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		next(w, r)
	}
}

func (s *Server) corsAndRecover(next http.Handler) http.Handler {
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
		"edition":       "plus",
		"version":       AppVersion,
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

// ---------- Meta, Stats & SSE ----------

func (s *Server) handleMetaHealth(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()
	rt := s.getSettings()
	forceRefresh := r.URL.Query().Get("refresh") == "1" || r.URL.Query().Get("refresh") == "true"

	var info *metatube.AppInfo
	var infoErr error
	var providers *metatube.ProvidersData
	var msSummary *mediaserver.LibrarySummary

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		info, infoErr = s.d.MetaTube.Health(ctx)
		if infoErr == nil {
			providers, _ = s.d.MetaTube.Providers(ctx)
		}
	}()
	go func() {
		defer wg.Done()
		msSummary = s.d.MediaServer.GetLibrarySummary(ctx, forceRefresh)
	}()
	wg.Wait()

	since24h := time.Now().Add(-24 * time.Hour)
	res := map[string]any{
		"edition":                  "plus",
		"version":                  AppVersion,
		"metatube_url":             rt.MetaTubeURL,
		"public_base_url":          rt.PublicBaseURL,
		"connected":                infoErr == nil,
		"info":                     info,
		"providers":                providers,
		"mediaserver_type":         rt.MediaServerType,
		"mediaserver":              msSummary,
		"translation_cache":        s.d.Store.CountTranslationCache(),
		"trailer_cooldowns":        s.d.Trailers.CooldownSnapshot(),
		"gateway_events_24h":       s.d.Store.CountEventLogsSince("gateway", since24h),
		"mediaserver_events_24h":   s.d.Store.CountEventLogsSince("mediaserver", since24h),
	}
	if infoErr != nil {
		res["error"] = infoErr.Error()
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleStatsOverview(w http.ResponseWriter, _ *http.Request) {
	ov, err := stats.Compute(s.d.Store)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, ov)
}

func (s *Server) handleSSEStream(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "streaming unsupported")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	ch := s.d.EventBus.Subscribe()
	defer s.d.EventBus.Unsubscribe(ch)

	_, _ = fmt.Fprintf(w, "event: ready\ndata: {\"ok\":true}\n\n")
	flusher.Flush()

	ping := time.NewTicker(20 * time.Second)
	defer ping.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case <-ping.C:
			_, _ = fmt.Fprintf(w, ": ping\n\n")
			flusher.Flush()
		case ev, open := <-ch:
			if !open {
				return
			}
			b, _ := json.Marshal(ev)
			_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", ev.Type, b)
			flusher.Flush()
		}
	}
}

// ---------- Settings & Connection Tests ----------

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
	_ = s.d.Watcher.Reload()
	s.d.Store.AddEventLog("settings", "info", "runtime settings updated", nil)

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

func (s *Server) handleTestQB(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()
	ver, err := s.d.QB.TestConnection(ctx)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "version": ver})
}

func (s *Server) handleTestNotify(w http.ResponseWriter, r *http.Request) {
	var ch config.NotifyChannel
	if err := decodeJSON(r, &ch); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	err := s.d.Notify.SendChannel(ctx, ch, notify.Message{
		Event: "test",
		Title: "mtt 测试通知",
		Body:  "如果你收到这条消息，说明通知渠道配置正常！",
		Time:  time.Now(),
	})
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// ---------- Libraries & Cleaner Tester ----------

func (s *Server) handleListLibraries(w http.ResponseWriter, _ *http.Request) {
	libs, err := s.d.Store.ListLibraries()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if libs == nil {
		libs = []db.Library{}
	}
	writeJSON(w, http.StatusOK, libs)
}

func (s *Server) handleCreateLibrary(w http.ResponseWriter, r *http.Request) {
	var lib db.Library
	if err := decodeJSON(r, &lib); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.validateLibraryAllowed(&lib); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := watcher.ValidateLibraryPaths(&lib); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	created, err := s.d.Store.CreateLibrary(&lib)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	_ = s.d.Watcher.Reload()
	writeJSON(w, http.StatusCreated, created)
}

func (s *Server) handleUpdateLibrary(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid library id")
		return
	}
	var lib db.Library
	if err := decodeJSON(r, &lib); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	lib.ID = id
	if err := s.validateLibraryAllowed(&lib); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := watcher.ValidateLibraryPaths(&lib); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	updated, err := s.d.Store.UpdateLibrary(&lib)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	_ = s.d.Watcher.Reload()
	writeJSON(w, http.StatusOK, updated)
}

func (s *Server) handleDeleteLibrary(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid library id")
		return
	}
	if err := s.d.Store.DeleteLibrary(id); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	_ = s.d.Watcher.Reload()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleScanLibrary(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid library id")
		return
	}
	var body struct {
		DryRun bool `json:"dry_run"`
	}
	_ = decodeJSON(r, &body)
	lib, err := s.d.Store.GetLibrary(id)
	if err != nil {
		writeError(w, http.StatusNotFound, "library not found")
		return
	}
	tasks, err := s.d.Watcher.ScanLibrary(lib, body.DryRun)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"enqueued": len(tasks), "tasks": tasks})
}

func (s *Server) handleCleanerTest(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Filenames []string `json:"filenames"`
		Words     []string `json:"words,omitempty"`
		Regexes   []string `json:"regexes,omitempty"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	rt := s.getSettings()
	cfg := parser.CleanerConfig{
		Words:          rt.CleanerWords,
		Regexes:        rt.CleanerRegexes,
		JunkExtensions: rt.JunkExtensions,
		JunkKeywords:   rt.JunkKeywords,
	}
	if len(body.Words) > 0 {
		cfg.Words = body.Words
	}
	if len(body.Regexes) > 0 {
		cfg.Regexes = body.Regexes
	}
	type result struct {
		Input          string             `json:"input"`
		Parsed         parser.ParseResult `json:"parsed"`
		Classification any                `json:"classification"`
	}
	out := make([]result, 0, len(body.Filenames))
	for _, fn := range body.Filenames {
		fn = strings.TrimSpace(fn)
		if fn == "" {
			continue
		}
		out = append(out, result{
			Input:          fn,
			Parsed:         parser.ParsePath(fn, cfg),
			Classification: parser.ClassifyFile(fn, 600*1024*1024, 50, cfg),
		})
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) validateLibraryAllowed(lib *db.Library) error {
	roots := s.d.Bootstrap.AllowedRoots
	if len(roots) == 0 {
		return nil
	}
	for _, p := range []string{lib.SourceDir, lib.TargetDir, lib.MetadataDir} {
		if strings.TrimSpace(p) == "" {
			continue
		}
		if _, err := fsutil.EnsureAllowedPath(p, roots); err != nil {
			return err
		}
	}
	return nil
}

// ---------- Tasks ----------

func (s *Server) handleListTasks(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	page, size := parsePagination(q.Get("page"), q.Get("page_size"))
	libID, _ := strconv.ParseInt(q.Get("library_id"), 10, 64)
	items, total, err := s.d.Store.ListTasks(db.TaskFilter{
		Status:    q.Get("status"),
		TaskType:  q.Get("task_type"),
		Query:     q.Get("q"),
		LibraryID: libID,
		Page:      page,
		PageSize:  size,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if items == nil {
		items = []db.Task{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "total": total, "page": page, "page_size": size})
}

func (s *Server) handleGetTask(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid task id")
		return
	}
	t, err := s.d.Store.GetTask(id)
	if err != nil {
		writeError(w, http.StatusNotFound, "task not found")
		return
	}
	writeJSON(w, http.StatusOK, t)
}

func (s *Server) handleEnqueueTask(w http.ResponseWriter, r *http.Request) {
	var body struct {
		LibraryID    int64  `json:"library_id"`
		SourcePath   string `json:"source_path"`
		ManualNumber string `json:"manual_number"`
		OverrideURL  string `json:"override_url"`
		DryRun       bool   `json:"dry_run"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if body.LibraryID <= 0 || strings.TrimSpace(body.SourcePath) == "" {
		writeError(w, http.StatusBadRequest, "library_id and source_path are required")
		return
	}
	if len(s.d.Bootstrap.AllowedRoots) > 0 {
		if _, err := fsutil.EnsureAllowedPath(body.SourcePath, s.d.Bootstrap.AllowedRoots); err != nil {
			writeError(w, http.StatusForbidden, err.Error())
			return
		}
	}
	t, err := s.d.Scheduler.EnqueueOrganize(body.LibraryID, body.SourcePath, body.ManualNumber, body.OverrideURL, body.DryRun)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, t)
}

func (s *Server) handleCancelTasks(w http.ResponseWriter, r *http.Request) {
	var body struct {
		IDs []int64 `json:"ids"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	// Safety guard: never allow empty batch cancellation
	if len(body.IDs) == 0 {
		writeError(w, http.StatusBadRequest, "ids must not be empty")
		return
	}
	n := s.d.Scheduler.CancelTasks(body.IDs)
	writeJSON(w, http.StatusOK, map[string]any{"cancelled": n})
}

func (s *Server) handleRetryTask(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid task id")
		return
	}
	var body struct {
		ManualNumber string `json:"manual_number"`
		OverrideURL  string `json:"override_url"`
	}
	_ = decodeJSON(r, &body)

	old, err := s.d.Store.GetTask(id)
	if err != nil {
		writeError(w, http.StatusNotFound, "task not found")
		return
	}
	num := body.ManualNumber
	if num == "" {
		num = old.ManualNumber
	}
	ovr := body.OverrideURL
	if ovr == "" {
		ovr = old.OverrideURL
	}
	created, err := s.d.Scheduler.EnqueueOrganize(old.LibraryID, old.SourcePath, num, ovr, false)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, created)
}

// ---------- Media, Stills, Crop Studio, Retranslate & Backfill ----------

func (s *Server) handleListMedia(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	page, size := parsePagination(q.Get("page"), q.Get("page_size"))
	libID, _ := strconv.ParseInt(q.Get("library_id"), 10, 64)
	items, total, err := s.d.Store.ListMediaItems(db.MediaFilter{
		Query:      q.Get("q"),
		LibraryID:  libID,
		SubKind:    q.Get("sub_kind"),
		MissingSub: q.Get("missing_sub") == "true",
		MissingArt: q.Get("missing_art") == "true",
		Page:       page,
		PageSize:   size,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if items == nil {
		items = []db.MediaItem{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "total": total, "page": page, "page_size": size})
}

func (s *Server) handleGetMedia(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid media id")
		return
	}
	m, err := s.d.Store.GetMediaByID(id)
	if err != nil {
		writeError(w, http.StatusNotFound, "media item not found")
		return
	}
	stills := s.d.Crop.ListStills(m)
	writeJSON(w, http.StatusOK, map[string]any{"media": m, "stills": stills})
}

func (s *Server) handleDeleteMedia(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid media id")
		return
	}
	if err := s.d.Store.DeleteMediaItem(id); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleMediaImage(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r.PathValue("id"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	kind := strings.ToLower(r.PathValue("kind"))
	m, err := s.d.Store.GetMediaByID(id)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	var p string
	switch kind {
	case "poster":
		p = m.PosterPath
	case "fanart":
		p = m.FanartPath
	case "thumb":
		p = m.ThumbPath
	default:
		http.NotFound(w, r)
		return
	}
	if p == "" {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "no-cache")
	http.ServeFile(w, r, p)
}

func (s *Server) handleListStills(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid media id")
		return
	}
	m, err := s.d.Store.GetMediaByID(id)
	if err != nil {
		writeError(w, http.StatusNotFound, "media not found")
		return
	}
	writeJSON(w, http.StatusOK, s.d.Crop.ListStills(m))
}

func (s *Server) handleMediaStillFile(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r.PathValue("id"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	name := filepath.Base(r.PathValue("name"))
	m, err := s.d.Store.GetMediaByID(id)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	metaDir := filepath.Dir(m.NFOPath)
	if metaDir == "" || metaDir == "." {
		metaDir = filepath.Dir(m.VideoPath)
	}
	extraDir := filepath.Join(metaDir, "extrafanart")
	target := filepath.Join(extraDir, name)
	if _, err := fsutil.EnsureAllowedPath(target, []string{extraDir}); err != nil {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	http.ServeFile(w, r, target)
}

func (s *Server) handleCropPreview(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid media id")
		return
	}
	q := r.URL.Query()
	pos := -1.0
	if pStr := q.Get("pos"); pStr != "" {
		if v, err := strconv.ParseFloat(pStr, 64); err == nil {
			pos = v
		}
	}
	ratio := 0.6667
	if rStr := q.Get("ratio"); rStr != "" {
		if v, err := strconv.ParseFloat(rStr, 64); err == nil && v > 0 {
			ratio = v
		}
	}
	badge := q.Get("badge")
	customURL := q.Get("url")

	data, ct, err := s.d.Crop.Preview(r.Context(), id, pos, ratio, customURL, badge)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(data)
}

func (s *Server) handleCropApply(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid media id")
		return
	}
	var body struct {
		Pos       float64 `json:"pos"`
		Ratio     float64 `json:"ratio"`
		URL       string  `json:"url"`
		WithBadge *bool   `json:"with_badge"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	updated, err := s.d.Crop.ApplyCrop(r.Context(), id, body.Pos, body.Ratio, body.URL, body.WithBadge)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, updated)
}

func (s *Server) handleCropStill(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid media id")
		return
	}
	var body struct {
		StillName string  `json:"still_name"`
		Pos       float64 `json:"pos"`
		RotateDeg int     `json:"rotate_deg"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	updated, err := s.d.Crop.ApplyLocalStillAsPoster(id, body.StillName, body.Pos, body.RotateDeg)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, updated)
}

func (s *Server) handleCropUpload(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid media id")
		return
	}
	if err := r.ParseMultipartForm(16 << 20); err != nil {
		writeError(w, http.StatusBadRequest, "invalid multipart form")
		return
	}
	file, _, err := r.FormFile("file")
	if err != nil {
		writeError(w, http.StatusBadRequest, "file field required")
		return
	}
	defer file.Close()
	raw, err := io.ReadAll(io.LimitReader(file, 16<<20))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	pos, _ := strconv.ParseFloat(r.FormValue("pos"), 64)
	if r.FormValue("pos") == "" {
		pos = 0.5
	}
	rot, _ := strconv.Atoi(r.FormValue("rotate_deg"))
	crop23 := r.FormValue("crop23") != "false"

	updated, err := s.d.Crop.ApplyUploadedPoster(id, raw, pos, rot, crop23)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, updated)
}

func (s *Server) handleRetranslate(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid media id")
		return
	}
	updated, err := s.d.Organizer.RetranslateItem(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	s.d.MediaServer.ScheduleRefresh(updated.VideoPath)
	writeJSON(w, http.StatusOK, updated)
}

func (s *Server) handleBackfill(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid media id")
		return
	}
	var body struct {
		Targets []string `json:"targets"`
		Force   bool     `json:"force"`
	}
	_ = decodeJSON(r, &body)
	updated, err := s.d.Organizer.BackfillAssets(r.Context(), id, body.Targets, body.Force)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	s.d.MediaServer.ScheduleRefresh(updated.VideoPath)
	writeJSON(w, http.StatusOK, updated)
}

func (s *Server) handlePreviewSheet(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid media id")
		return
	}
	m, err := s.d.Store.GetMediaByID(id)
	if err != nil {
		writeError(w, http.StatusNotFound, "media not found")
		return
	}
	sheets, err := s.d.Preview.Lookup(r.Context(), m.NumberNorm)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, sheets)
}

// ---------- Trailers ----------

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

// ---------- Wash & Trash ----------

func (s *Server) handleWashPlan(w http.ResponseWriter, r *http.Request) {
	var body struct {
		LibraryID int64 `json:"library_id"`
	}
	_ = decodeJSON(r, &body)
	plan, err := s.d.Washer.BuildLibraryDedupPlan(body.LibraryID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, plan)
}

func (s *Server) handleWashApply(w http.ResponseWriter, r *http.Request) {
	var body struct {
		PlanID string `json:"plan_id"`
	}
	if err := decodeJSON(r, &body); err != nil || strings.TrimSpace(body.PlanID) == "" {
		writeError(w, http.StatusBadRequest, "plan_id is required")
		return
	}
	applied, err := s.d.Washer.ApplyPlan(r.Context(), body.PlanID)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"applied": applied})
}

func (s *Server) handleListTrash(w http.ResponseWriter, r *http.Request) {
	includeRestored := r.URL.Query().Get("include_restored") == "true"
	items, err := s.d.Store.ListTrashRecords(includeRestored)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if items == nil {
		items = []db.TrashRecord{}
	}
	writeJSON(w, http.StatusOK, items)
}

func (s *Server) handleRestoreTrash(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid trash id")
		return
	}
	var body struct {
		Mode string `json:"mode"` // original | coexist
	}
	_ = decodeJSON(r, &body)
	if body.Mode == "" {
		body.Mode = "coexist"
	}
	restored, err := s.d.Trash.Restore(id, body.Mode)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"restored_path": restored})
}

func (s *Server) handleDeleteTrash(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid trash id")
		return
	}
	if err := s.d.Trash.DeletePermanent(id); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handlePurgeTrash(w http.ResponseWriter, r *http.Request) {
	var body struct {
		All bool `json:"all"`
	}
	_ = decodeJSON(r, &body)
	n, err := s.d.Trash.Purge(body.All)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"purged": n})
}

// ---------- Subtitles ----------

func (s *Server) handleSyncSubtitles(w http.ResponseWriter, r *http.Request) {
	stats, err := s.d.Subtitle.SyncAllIndexes(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, stats)
}

func (s *Server) handleSearchSubtitles(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	num := strings.TrimSpace(q.Get("number"))
	part, _ := strconv.Atoi(q.Get("part"))
	xunlei := q.Get("xunlei") != "false"
	cands, err := s.d.Subtitle.Search(r.Context(), num, part, xunlei)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if cands == nil {
		cands = []subtitle.Candidate{}
	}
	writeJSON(w, http.StatusOK, cands)
}

func (s *Server) handleApplySubtitle(w http.ResponseWriter, r *http.Request) {
	var body struct {
		MediaID     int64              `json:"media_id"`
		Candidate   subtitle.Candidate `json:"candidate"`
		RedrawBadge bool               `json:"redraw_badge"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	dst, err := s.d.Subtitle.Apply(r.Context(), body.MediaID, body.Candidate, body.RedrawBadge)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"path": dst})
}

// ---------- Integrations & Bridge ----------

func (s *Server) handleQBWebhook(w http.ResponseWriter, r *http.Request) {
	var p qbittorrent.WebhookPayload
	if err := decodeJSON(r, &p); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	n := s.d.QB.HandleWebhook(r.Context(), p)
	writeJSON(w, http.StatusOK, map[string]any{"enqueued": n})
}

func (s *Server) handleQBPoll(w http.ResponseWriter, r *http.Request) {
	n, err := s.d.QB.PollOnce(r.Context())
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"enqueued": n})
}

func (s *Server) handleMediaServerRefresh(w http.ResponseWriter, r *http.Request) {
	if err := s.d.MediaServer.RefreshNow(r.Context(), nil); err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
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

func (s *Server) handleMediaServerGenerateTrailers(w http.ResponseWriter, r *http.Request) {
	ran, err := s.d.MediaServer.TriggerGenerateTrailersAndScan(r.Context())
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"triggered": ran})
}

func (s *Server) handleGatewayDiagnose(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Filename       string `json:"filename"`
		ResolveTrailer bool   `json:"resolve_trailer"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	rt := s.getSettings()
	cfg := parser.CleanerConfig{
		Words:          rt.CleanerWords,
		Regexes:        rt.CleanerRegexes,
		JunkExtensions: rt.JunkExtensions,
		JunkKeywords:   rt.JunkKeywords,
	}
	parsed := parser.ParsePath(strings.TrimSpace(body.Filename), cfg)
	resp := map[string]any{"parsed": parsed}
	if parsed.Number == "" {
		writeJSON(w, http.StatusOK, resp)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	hits, err := s.d.MetaTube.SearchMovieWithFallback(ctx, parsed, "", "", "")
	if err != nil {
		resp["search_error"] = err.Error()
		writeJSON(w, http.StatusOK, resp)
		return
	}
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
	writeJSON(w, http.StatusOK, resp)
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

// handleBridgeCheck exposes GET /api/v1/bridge/check?number=SSIS-001 for upstream subscription/download tools.
func (s *Server) handleBridgeCheck(w http.ResponseWriter, r *http.Request) {
	num := strings.TrimSpace(r.URL.Query().Get("number"))
	if num == "" {
		writeError(w, http.StatusBadRequest, "number query parameter is required")
		return
	}
	items, err := s.d.Store.FindMediaByNumber(num)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if len(items) == 0 {
		writeJSON(w, http.StatusOK, map[string]any{
			"exists": false,
			"number": strings.ToUpper(num),
		})
		return
	}
	best := items[0]
	writeJSON(w, http.StatusOK, map[string]any{
		"exists":        true,
		"number":        best.NumberNorm,
		"count":         len(items),
		"best_score":    best.QualityScore,
		"resolution":    best.Resolution,
		"sub_kind":      best.SubKind,
		"is_uncensored": best.IsUncensored,
		"has_trailer":   best.HasTrailer,
		"still_count":   best.StillCount,
	})
}

// ---------- Audit, Cache, Logs & DB Backup ----------

func (s *Server) handleAuditScan(w http.ResponseWriter, r *http.Request) {
	sum, err := s.d.Audit.RunScan(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, sum)
}

func (s *Server) handleListAuditIssues(w http.ResponseWriter, r *http.Request) {
	status := r.URL.Query().Get("status")
	if status == "" {
		status = "open"
	}
	issues, err := s.d.Store.ListAuditIssues(status)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if issues == nil {
		issues = []db.AuditIssue{}
	}
	writeJSON(w, http.StatusOK, issues)
}

func (s *Server) handleFixAuditIssue(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid issue id")
		return
	}
	if err := s.d.Audit.FixIssue(r.Context(), id); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleIgnoreAuditIssue(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid issue id")
		return
	}
	if err := s.d.Store.UpdateAuditIssueStatus(id, "ignored"); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleCacheDomains(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"domains":           s.d.Resilience.Stats(s.d.Store.CountTranslationCache(), s.d.Store.CountSubtitles()),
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
	if dom == "subtitles" || dom == "all" {
		_ = s.d.Store.ClearSubtitlesBySource("")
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
	sb.WriteString(fmt.Sprintf("# mtt Diagnostic Export (version=%s, exported=%s)\n", AppVersion, time.Now().Format(time.RFC3339)))
	sb.WriteString("# Secrets, API keys, tokens, passwords, IPs, and private hosts have been redacted.\n\n")
	for _, l := range logs {
		sb.WriteString(fmt.Sprintf("%s [%s] [%s] %s %s\n",
			l.CreatedAt.Format(time.RFC3339), strings.ToUpper(l.Level), l.Module, l.Message, l.MetaJSON))
	}
	sanitized := SanitizeDiagnosticText(sb.String(), s.getSettings(), s.d.Auth.APIKey())
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="mtt-logs-%s.txt"`, time.Now().Format("20060102-150405")))
	_, _ = w.Write([]byte(sanitized))
}

func (s *Server) handleDBBackup(w http.ResponseWriter, _ *http.Request) {
	rt := s.getSettings()
	path, err := s.d.Store.BackupNow("manual", rt.BackupRetentionCount)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	fi, _ := os.Stat(path)
	var sz int64
	if fi != nil {
		sz = fi.Size()
	}
	writeJSON(w, http.StatusOK, map[string]any{"path": filepath.Base(path), "size_bytes": sz})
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

func parseID(raw string) (int64, error) {
	return strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
}

func parsePagination(pStr, sStr string) (int, int) {
	page, _ := strconv.Atoi(pStr)
	if page < 1 {
		page = 1
	}
	size, _ := strconv.Atoi(sStr)
	if size < 1 {
		size = 30
	}
	if size > 200 {
		size = 200
	}
	return page, size
}
