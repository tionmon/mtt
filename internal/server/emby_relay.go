package server

import (
	"crypto/subtle"
	"encoding/base64"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/mtt-project/mtt/internal/db"
)

var reEmbyAuthToken = regexp.MustCompile(`(?i)Token="([^"]+)"`)

func (s *Server) registerEmbyRelayRoutes() {
	embyAuth := s.requireEmbyRelayAuth

	// Exact endpoints called by SYMEDIA (and MoviePilot / AutoSymlink / CD2 STRM tools)
	// when notifying an Emby Server to scan newly created .strm files!
	for _, prefix := range []string{"/emby", ""} {
		s.mux.HandleFunc("GET "+prefix+"/System/Info", embyAuth(s.handleEmbySystemInfo))
		s.mux.HandleFunc("GET "+prefix+"/System/Info/Public", s.handleEmbySystemInfo)
		s.mux.HandleFunc("GET "+prefix+"/Items/Counts", embyAuth(s.handleEmbyItemsCounts))
		s.mux.HandleFunc("GET "+prefix+"/Library/SelectableMediaFolders", embyAuth(s.handleEmbySelectableMediaFolders))
		s.mux.HandleFunc("GET "+prefix+"/Library/VirtualFolders", embyAuth(s.handleEmbyVirtualFolders))
		s.mux.HandleFunc("GET "+prefix+"/Items", embyAuth(s.handleEmbyItems))
		s.mux.HandleFunc("POST "+prefix+"/Items/{id}/Refresh", embyAuth(s.handleEmbyItemRefresh))
		s.mux.HandleFunc("POST "+prefix+"/Library/Media/Updated", embyAuth(s.handleEmbyMediaUpdated))
		s.mux.HandleFunc("POST "+prefix+"/Library/Refresh", embyAuth(s.handleEmbyLibraryRefresh))
	}
}

// requireEmbyRelayAuth accepts mtt API Key / Session, X-Emby-Token / X-MediaBrowser-Token /
// ?api_key= matching either mtt's API key or the configured Emby API key, or private LAN/loopback.
func (s *Server) requireEmbyRelayAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if ok, _ := s.d.Auth.IsAuthenticated(r); ok {
			next(w, r)
			return
		}
		if s.matchesRelayToken(r) || isRelayPrivateLAN(r) {
			next(w, r)
			return
		}
		writeError(w, http.StatusUnauthorized, "unauthorized")
	}
}

func (s *Server) matchesRelayToken(r *http.Request) bool {
	var candidates []string
	for _, raw := range []string{
		r.Header.Get("X-Emby-Token"),
		r.Header.Get("X-MediaBrowser-Token"),
		r.Header.Get("X-API-Key"),
		r.URL.Query().Get("api_key"),
		r.URL.Query().Get("X-Emby-Token"),
	} {
		if t := strings.TrimSpace(raw); t != "" {
			candidates = append(candidates, t)
		}
	}
	if authz := r.Header.Get("Authorization"); authz != "" {
		if m := reEmbyAuthToken.FindStringSubmatch(authz); len(m) == 2 {
			candidates = append(candidates, strings.TrimSpace(m[1]))
		}
		if authz2 := r.Header.Get("X-Emby-Authorization"); authz2 != "" {
			if m := reEmbyAuthToken.FindStringSubmatch(authz2); len(m) == 2 {
				candidates = append(candidates, strings.TrimSpace(m[1]))
			}
		}
	}

	validKeys := []string{strings.TrimSpace(s.d.Auth.APIKey())}
	if rt := s.getSettings(); rt != nil && strings.TrimSpace(rt.MediaServerAPIKey) != "" {
		validKeys = append(validKeys, strings.TrimSpace(rt.MediaServerAPIKey))
	}
	for _, c := range candidates {
		for _, k := range validKeys {
			if k != "" && subtle.ConstantTimeCompare([]byte(c), []byte(k)) == 1 {
				return true
			}
		}
	}
	return false
}

func isRelayPrivateLAN(r *http.Request) bool {
	host, _, err := net.SplitHostPort(strings.TrimSpace(r.RemoteAddr))
	if err != nil {
		host = strings.TrimSpace(r.RemoteAddr)
	}
	ip := net.ParseIP(host)
	return ip != nil && (ip.IsLoopback() || ip.IsPrivate())
}

func (s *Server) handleEmbySystemInfo(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"ServerName": "mtt-emby-relay",
		"Version":    "4.10.0.0",
		"Id":         "mtt-emby-relay-server",
		"App":        "mtt",
		"MttVersion": AppVersion,
	})
}

func (s *Server) handleEmbyItemsCounts(w http.ResponseWriter, _ *http.Request) {
	_, total, _ := s.d.Store.ListMediaItems(db.MediaFilter{Page: 1, PageSize: 1})
	writeJSON(w, http.StatusOK, map[string]any{
		"MovieCount": total,
		"SeriesCount": 0,
		"EpisodeCount": 0,
		"ItemCount": total,
	})
}

// handleEmbySelectableMediaFolders advertises every enabled mtt library's SourceDir (Folder A)
// in Emby's exact /emby/Library/SelectableMediaFolders schema so SYMEDIA routes refreshes to mtt.
func (s *Server) handleEmbySelectableMediaFolders(w http.ResponseWriter, _ *http.Request) {
	libs, err := s.d.Store.ListLibraries()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	type subFolder struct {
		Name                     string `json:"Name"`
		ID                       string `json:"Id"`
		Path                     string `json:"Path"`
		IsUserAccessConfigurable bool   `json:"IsUserAccessConfigurable"`
	}
	type selectableFolder struct {
		Name                     string      `json:"Name"`
		ID                       string      `json:"Id"`
		Guid                     string      `json:"Guid"`
		SubFolders               []subFolder `json:"SubFolders"`
		IsUserAccessConfigurable bool        `json:"IsUserAccessConfigurable"`
	}
	out := make([]selectableFolder, 0, len(libs))
	for _, lib := range libs {
		if !lib.Enabled || strings.TrimSpace(lib.SourceDir) == "" {
			continue
		}
		cleanSrc := filepath.ToSlash(filepath.Clean(lib.SourceDir))
		out = append(out, selectableFolder{
			Name: lib.Name,
			ID:   fmt.Sprintf("mtt-lib-%d", lib.ID),
			Guid: fmt.Sprintf("mtt-guid-%d", lib.ID),
			SubFolders: []subFolder{
				{
					Name:                     filepath.Base(cleanSrc),
					ID:                       fmt.Sprintf("mtt-root-%d", lib.ID),
					Path:                     cleanSrc,
					IsUserAccessConfigurable: true,
				},
			},
			IsUserAccessConfigurable: true,
		})
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleEmbyVirtualFolders(w http.ResponseWriter, _ *http.Request) {
	libs, err := s.d.Store.ListLibraries()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	type vf struct {
		Name           string   `json:"Name"`
		Locations      []string `json:"Locations"`
		CollectionType string   `json:"CollectionType"`
		ItemID         string   `json:"ItemId"`
		ID             string   `json:"Id"`
		Guid           string   `json:"Guid"`
	}
	out := make([]vf, 0, len(libs))
	for _, lib := range libs {
		if !lib.Enabled || strings.TrimSpace(lib.SourceDir) == "" {
			continue
		}
		cleanSrc := filepath.ToSlash(filepath.Clean(lib.SourceDir))
		out = append(out, vf{
			Name:           lib.Name,
			Locations:      []string{cleanSrc},
			CollectionType: "movies",
			ItemID:         fmt.Sprintf("mtt-lib-%d", lib.ID),
			ID:             fmt.Sprintf("mtt-lib-%d", lib.ID),
			Guid:           fmt.Sprintf("mtt-guid-%d", lib.ID),
		})
	}
	writeJSON(w, http.StatusOK, out)
}

// handleEmbyItems lists live subdirectories under the requested mtt library's SourceDir
// so SYMEDIA immediately discovers even brand-new movie subfolders and invokes targeted refresh.
func (s *Server) handleEmbyItems(w http.ResponseWriter, r *http.Request) {
	parentID := strings.TrimSpace(r.URL.Query().Get("ParentId"))
	libs, err := s.d.Store.ListLibraries()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	var matched []db.Library
	if parentID != "" {
		if libID, _, ok := parseRelayID(parentID); ok {
			for _, lib := range libs {
				if lib.Enabled && lib.ID == libID {
					matched = append(matched, lib)
					break
				}
			}
		}
	} else {
		for _, lib := range libs {
			if lib.Enabled && strings.TrimSpace(lib.SourceDir) != "" {
				matched = append(matched, lib)
			}
		}
	}

	type embyFolderItem struct {
		Name     string `json:"Name"`
		ID       string `json:"Id"`
		Path     string `json:"Path"`
		Type     string `json:"Type"`
		IsFolder bool   `json:"IsFolder"`
	}

	items := make([]embyFolderItem, 0, 32)
	for _, lib := range matched {
		root := filepath.Clean(lib.SourceDir)
		rootDepth := strings.Count(filepath.ToSlash(root), "/")
		_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
			if err != nil || !d.IsDir() {
				return nil
			}
			if p == root {
				return nil
			}
			name := d.Name()
			lower := strings.ToLower(name)
			if strings.HasPrefix(name, ".") || lower == "trailers" || lower == "extrafanart" || lower == "extras" || lower == ".mtt-trash" {
				return filepath.SkipDir
			}
			slashP := filepath.ToSlash(p)
			depth := strings.Count(slashP, "/") - rootDepth
			if depth > 3 {
				return filepath.SkipDir
			}
			items = append(items, embyFolderItem{
				Name:     name,
				ID:       encodeRelayDirID(lib.ID, slashP),
				Path:     slashP,
				Type:     "Folder",
				IsFolder: true,
			})
			return nil
		})
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"Items":            items,
		"TotalRecordCount": len(items),
	})
}

// handleEmbyItemRefresh receives SYMEDIA's targeted POST /emby/Items/{id}/Refresh?Recursive=true,
// scans ONLY that subfolder (or library root), enqueues unorganized .strm/video files into mtt Organizer,
// and replies 204 No Content immediately (exact Emby contract).
func (s *Server) handleEmbyItemRefresh(w http.ResponseWriter, r *http.Request) {
	itemID := strings.TrimSpace(r.PathValue("id"))
	libID, dirPath, ok := parseRelayID(itemID)

	totalEnqueued := 0
	var scannedDesc string

	if ok {
		lib, err := s.d.Store.GetLibrary(libID)
		if err == nil && lib != nil && lib.Enabled {
			target := lib.SourceDir
			if dirPath != "" {
				target = filepath.FromSlash(dirPath)
			}
			scannedDesc = target
			tasks, scanErr := s.d.Watcher.ScanPath(lib, target, false)
			if scanErr != nil {
				s.d.Store.AddEventLog("emby-relay", "warn",
					fmt.Sprintf("refresh item=%s path=%q scan error: %v", itemID, target, scanErr), nil)
			} else {
				totalEnqueued += len(tasks)
			}
		}
	} else {
		// Graceful fallback if caller sent a legacy Emby numeric folder ID: incremental scan all enabled libraries.
		scannedDesc = "all-enabled-libraries"
		if libs, err := s.d.Store.ListLibraries(); err == nil {
			for i := range libs {
				if !libs[i].Enabled {
					continue
				}
				if tasks, err := s.d.Watcher.ScanLibrary(&libs[i], false); err == nil {
					totalEnqueued += len(tasks)
				}
			}
		}
	}

	s.d.Store.AddEventLog("emby-relay", "info",
		fmt.Sprintf("refresh received: item=%s target=%q -> enqueued %d new file(s)", itemID, scannedDesc, totalEnqueued),
		nil)
	w.WriteHeader(http.StatusNoContent)
}

// handleEmbyMediaUpdated handles standard Emby POST /emby/Library/Media/Updated payloads
// ({"Updates":[{"Path":"...","UpdateType":"Created"}]}), routing each path to its matching mtt library.
func (s *Server) handleEmbyMediaUpdated(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Updates []struct {
			Path       string `json:"Path"`
			UpdateType string `json:"UpdateType"`
		} `json:"Updates"`
	}
	_ = decodeJSON(r, &body)

	libs, err := s.d.Store.ListLibraries()
	if err != nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}

	totalEnqueued := 0
	matchedPaths := 0
	for _, up := range body.Updates {
		p := strings.TrimSpace(up.Path)
		if p == "" {
			continue
		}
		lib := matchLongestSourceLibrary(libs, p)
		if lib == nil {
			continue
		}
		matchedPaths++
		if tasks, err := s.d.Watcher.ScanPath(lib, p, false); err == nil {
			totalEnqueued += len(tasks)
		}
	}

	// If payload had no updates list, fall back to incremental scan across enabled libraries
	if len(body.Updates) == 0 {
		for i := range libs {
			if libs[i].Enabled {
				if tasks, err := s.d.Watcher.ScanLibrary(&libs[i], false); err == nil {
					totalEnqueued += len(tasks)
				}
			}
		}
	}

	s.d.Store.AddEventLog("emby-relay", "info",
		fmt.Sprintf("media/updated received: updates=%d matched=%d -> enqueued %d new file(s)",
			len(body.Updates), matchedPaths, totalEnqueued),
		nil)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleEmbyLibraryRefresh(w http.ResponseWriter, _ *http.Request) {
	totalEnqueued := 0
	if libs, err := s.d.Store.ListLibraries(); err == nil {
		for i := range libs {
			if !libs[i].Enabled {
				continue
			}
			if tasks, err := s.d.Watcher.ScanLibrary(&libs[i], false); err == nil {
				totalEnqueued += len(tasks)
			}
		}
	}
	s.d.Store.AddEventLog("emby-relay", "info",
		fmt.Sprintf("full library refresh relay received -> enqueued %d new file(s)", totalEnqueued),
		nil)
	w.WriteHeader(http.StatusNoContent)
}

func encodeRelayDirID(libID int64, slashPath string) string {
	raw := fmt.Sprintf("%d|%s", libID, slashPath)
	return "mtt-dir-" + base64.RawURLEncoding.EncodeToString([]byte(raw))
}

func parseRelayID(id string) (libID int64, dirPath string, ok bool) {
	switch {
	case strings.HasPrefix(id, "mtt-lib-"):
		n, err := strconv.ParseInt(strings.TrimPrefix(id, "mtt-lib-"), 10, 64)
		return n, "", err == nil && n > 0
	case strings.HasPrefix(id, "mtt-root-"):
		n, err := strconv.ParseInt(strings.TrimPrefix(id, "mtt-root-"), 10, 64)
		return n, "", err == nil && n > 0
	case strings.HasPrefix(id, "mtt-dir-"):
		raw, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(id, "mtt-dir-"))
		if err != nil {
			return 0, "", false
		}
		parts := strings.SplitN(string(raw), "|", 2)
		if len(parts) != 2 {
			return 0, "", false
		}
		n, err := strconv.ParseInt(parts[0], 10, 64)
		if err != nil || n <= 0 {
			return 0, "", false
		}
		return n, parts[1], true
	default:
		return 0, "", false
	}
}

func matchLongestSourceLibrary(libs []db.Library, rawPath string) *db.Library {
	cleanP := filepath.ToSlash(filepath.Clean(rawPath))
	var best *db.Library
	bestLen := -1
	for i := range libs {
		if !libs[i].Enabled || strings.TrimSpace(libs[i].SourceDir) == "" {
			continue
		}
		src := strings.TrimRight(filepath.ToSlash(filepath.Clean(libs[i].SourceDir)), "/")
		if cleanP == src || strings.HasPrefix(cleanP, src+"/") {
			if len(src) > bestLen {
				best = &libs[i]
				bestLen = len(src)
			}
		}
	}
	return best
}
