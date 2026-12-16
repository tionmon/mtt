package mediaserver

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/mtt-project/mtt/internal/config"
	"github.com/mtt-project/mtt/internal/metatube"
)

type ServerInfo struct {
	ServerName string `json:"ServerName"`
	Version    string `json:"Version"`
	ID         string `json:"Id"`
}

type ActorSyncResult struct {
	Checked  int      `json:"checked"`
	Updated  int      `json:"updated"`
	Skipped  int      `json:"skipped"`
	Failures []string `json:"failures,omitempty"`
}

type Service struct {
	mt          *metatube.Client
	getSettings func() *config.RuntimeSettings
	onLog       func(level, msg string)

	mu           sync.Mutex
	pendingPaths map[string]struct{}
	timer        *time.Timer
	stopped      bool
}

func NewService(mt *metatube.Client, getSettings func() *config.RuntimeSettings, onLog func(level, msg string)) *Service {
	return &Service{
		mt:           mt,
		getSettings:  getSettings,
		onLog:        onLog,
		pendingPaths: make(map[string]struct{}),
	}
}

func (s *Service) Stop() {
	s.mu.Lock()
	s.stopped = true
	if s.timer != nil {
		s.timer.Stop()
	}
	s.mu.Unlock()
}

// ScheduleRefresh coalesces rapid organize/crop/subtitle completions into a single
// debounced batch Emby/Jellyfin library scan call (default 15s) to prevent scan storms.
func (s *Service) ScheduleRefresh(path string) {
	rt := s.getSettings()
	if rt.MediaServerType == "" || rt.MediaServerType == "none" || strings.TrimSpace(rt.MediaServerURL) == "" {
		return
	}
	debounceSec := rt.MediaServerDebounceSec
	if debounceSec <= 0 {
		debounceSec = 15
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped {
		return
	}
	if strings.TrimSpace(path) != "" {
		s.pendingPaths[path] = struct{}{}
	}
	if s.timer != nil {
		s.timer.Reset(time.Duration(debounceSec) * time.Second)
		return
	}
	s.timer = time.AfterFunc(time.Duration(debounceSec)*time.Second, func() {
		s.flushRefresh()
	})
}

func (s *Service) flushRefresh() {
	s.mu.Lock()
	paths := make([]string, 0, len(s.pendingPaths))
	for p := range s.pendingPaths {
		paths = append(paths, p)
	}
	s.pendingPaths = make(map[string]struct{})
	s.timer = nil
	s.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := s.RefreshNow(ctx, paths); err != nil {
		if s.onLog != nil {
			s.onLog("warn", fmt.Sprintf("media server debounced refresh failed: %v", err))
		}
	} else if s.onLog != nil {
		s.onLog("info", fmt.Sprintf("media server batch refresh triggered for %d updated paths", len(paths)))
	}
}

func (s *Service) TestConnection(ctx context.Context) (*ServerInfo, error) {
	rt := s.getSettings()
	base, key, err := requireServerConfig(rt)
	if err != nil {
		return nil, err
	}
	hc := config.NewHTTPClient("", 12*time.Second)
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, base+"/System/Info", nil)
	setAuthHeader(req, key)
	resp, err := hc.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("media server HTTP %d", resp.StatusCode)
	}
	var info ServerInfo
	if err := json.NewDecoder(resp.Body).Decode(&info); err != nil {
		return nil, err
	}
	return &info, nil
}

func (s *Service) RefreshNow(ctx context.Context, paths []string) error {
	rt := s.getSettings()
	base, key, err := requireServerConfig(rt)
	if err != nil {
		return err
	}
	hc := config.NewHTTPClient("", 15*time.Second)

	// Prefer targeted path updates on Emby when paths are supplied
	if strings.EqualFold(rt.MediaServerType, "emby") && len(paths) > 0 {
		type updateItem struct {
			Path       string `json:"Path"`
			UpdateType string `json:"UpdateType"`
		}
		payload := struct {
			Updates []updateItem `json:"Updates"`
		}{}
		for _, p := range paths {
			payload.Updates = append(payload.Updates, updateItem{Path: p, UpdateType: "Modified"})
		}
		b, _ := json.Marshal(payload)
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, base+"/Library/Media/Updated", bytes.NewReader(b))
		req.Header.Set("Content-Type", "application/json")
		setAuthHeader(req, key)
		resp, err := hc.Do(req)
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode >= 200 && resp.StatusCode < 300 {
				return nil
			}
		}
	}

	// Fallback / Jellyfin universal library refresh
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, base+"/Library/Refresh", nil)
	setAuthHeader(req, key)
	resp, err := hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return fmt.Errorf("library refresh HTTP %d", resp.StatusCode)
	}
	return nil
}

// BackfillMissingActorAvatars finds Emby/Jellyfin Person entries missing a Primary avatar,
// cleans invisible/zero-width characters from actor names, looks up avatars via MetaTube
// (Gfriends etc.), and uploads them back to Emby/Jellyfin.
func (s *Service) BackfillMissingActorAvatars(ctx context.Context, limit int) (*ActorSyncResult, error) {
	rt := s.getSettings()
	base, key, err := requireServerConfig(rt)
	if err != nil {
		return nil, err
	}
	if limit <= 0 || limit > 500 {
		limit = 100
	}

	hc := config.NewHTTPClient("", 20*time.Second)
	u := fmt.Sprintf("%s/Persons?Fields=PrimaryImageAspectRatio&Limit=%d&Recursive=true", base, limit)
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	setAuthHeader(req, key)
	resp, err := hc.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("list persons HTTP %d", resp.StatusCode)
	}

	var list struct {
		Items []struct {
			ID        string            `json:"Id"`
			Name      string            `json:"Name"`
			ImageTags map[string]string `json:"ImageTags"`
		} `json:"Items"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&list); err != nil {
		return nil, err
	}

	res := &ActorSyncResult{}
	imgHC := config.NewHTTPClient(rt.ProxyURL, 20*time.Second)

	for _, person := range list.Items {
		res.Checked++
		if person.ImageTags != nil && person.ImageTags["Primary"] != "" {
			res.Skipped++
			continue
		}
		cleanName := cleanActorNameForLookup(person.Name)
		if cleanName == "" {
			res.Skipped++
			continue
		}
		hits, err := s.mt.SearchActors(ctx, cleanName)
		if err != nil || len(hits) == 0 {
			res.Skipped++
			continue
		}
		imgURL := ""
		for _, h := range hits {
			if len(h.Images) > 0 && strings.TrimSpace(h.Images[0]) != "" {
				imgURL = strings.TrimSpace(h.Images[0])
				break
			}
		}
		if imgURL == "" {
			res.Skipped++
			continue
		}

		// Download actor portrait
		imgReq, _ := http.NewRequestWithContext(ctx, http.MethodGet, imgURL, nil)
		imgReq.Header.Set("User-Agent", "Mozilla/5.0")
		imgResp, err := imgHC.Do(imgReq)
		if err != nil || imgResp.StatusCode != http.StatusOK {
			if imgResp != nil {
				imgResp.Body.Close()
			}
			res.Failures = append(res.Failures, cleanName+": download failed")
			continue
		}
		rawImg, _ := io.ReadAll(io.LimitReader(imgResp.Body, 8*1024*1024))
		ct := imgResp.Header.Get("Content-Type")
		imgResp.Body.Close()
		if len(rawImg) < 512 {
			res.Failures = append(res.Failures, cleanName+": image too small")
			continue
		}
		if !strings.HasPrefix(ct, "image/") {
			ct = "image/jpeg"
		}

		// Upload Base64 image to Emby/Jellyfin /Items/{Id}/Images/Primary
		b64 := base64.StdEncoding.EncodeToString(rawImg)
		upURL := fmt.Sprintf("%s/Items/%s/Images/Primary", base, url.PathEscape(person.ID))
		upReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, upURL, strings.NewReader(b64))
		upReq.Header.Set("Content-Type", ct)
		setAuthHeader(upReq, key)
		upResp, err := hc.Do(upReq)
		if err != nil || upResp.StatusCode >= 400 {
			if upResp != nil {
				upResp.Body.Close()
			}
			res.Failures = append(res.Failures, cleanName+": upload failed")
			continue
		}
		upResp.Body.Close()
		res.Updated++
	}
	return res, nil
}

// HandleWebhook processes Emby/Jellyfin incoming Webhook notifications (e.g. library.new).
func (s *Service) HandleWebhook(body []byte) (event string, itemName string) {
	var raw map[string]any
	if json.Unmarshal(body, &raw) != nil {
		return "", ""
	}
	if ev, ok := raw["Event"].(string); ok {
		event = ev
	} else if ev, ok := raw["NotificationType"].(string); ok {
		event = ev
	}
	if item, ok := raw["Item"].(map[string]any); ok {
		if n, ok := item["Name"].(string); ok {
			itemName = n
		}
	} else if n, ok := raw["Name"].(string); ok {
		itemName = n
	}

	// If configured, asynchronously backfill missing actor portraits on library.new
	rt := s.getSettings()
	if rt.MediaServerAutoActorSync && (strings.Contains(strings.ToLower(event), "library.new") || strings.Contains(strings.ToLower(event), "itemadded")) {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
			defer cancel()
			_, _ = s.BackfillMissingActorAvatars(ctx, 25)
		}()
	}
	return event, itemName
}

func cleanActorNameForLookup(name string) string {
	var b strings.Builder
	for _, r := range name {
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

func requireServerConfig(rt *config.RuntimeSettings) (string, string, error) {
	base := strings.TrimRight(strings.TrimSpace(rt.MediaServerURL), "/")
	key := strings.TrimSpace(rt.MediaServerAPIKey)
	if base == "" || key == "" {
		return "", "", errors.New("media_server_url and media_server_api_key are required")
	}
	return base, key, nil
}

func setAuthHeader(req *http.Request, apiKey string) {
	req.Header.Set("X-Emby-Token", apiKey)
	req.Header.Set("X-MediaBrowser-Token", apiKey)
}
