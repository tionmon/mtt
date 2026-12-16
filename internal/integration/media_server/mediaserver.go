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
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/mtt-project/mtt/internal/config"
	"github.com/mtt-project/mtt/internal/fsutil"
	"github.com/mtt-project/mtt/internal/metatube"
	"github.com/mtt-project/mtt/internal/parser"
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

type EnrichResult struct {
	Checked        int      `json:"checked"`
	Enriched       int      `json:"enriched"`
	StillsUploaded int      `json:"stills_uploaded"`
	Skipped        int      `json:"skipped"`
	Failures       []string `json:"failures,omitempty"`
}

type LibrarySummary struct {
	Connected         bool   `json:"connected"`
	ServerName        string `json:"server_name,omitempty"`
	Version           string `json:"version,omitempty"`
	TotalMovies       int    `json:"total_movies"`
	WithStillsCount   int    `json:"with_stills_count"`
	WithTrailerCount  int    `json:"with_trailer_count"`
	WithMetaTubeCount int    `json:"with_metatube_count"`
	Error             string `json:"error,omitempty"`
}

type embyMovieItem struct {
	ID                string            `json:"Id"`
	Name              string            `json:"Name"`
	Path              string            `json:"Path"`
	ProviderIds       map[string]string `json:"ProviderIds"`
	BackdropImageTags []string          `json:"BackdropImageTags"`
	LocalTrailerCount int               `json:"LocalTrailerCount"`
}

type Service struct {
	mt          *metatube.Client
	getSettings func() *config.RuntimeSettings
	onLog       func(level, msg string)

	mu           sync.Mutex
	pendingPaths map[string]struct{}
	timer        *time.Timer
	trailerTimer *time.Timer
	recentItems  map[string]time.Time
	trailerMu    sync.Mutex
	stopped      bool

	// Reusable pooled HTTP clients (avoid recreating TCP/TLS pools per movie)
	hcMu       sync.Mutex
	embyHC     *http.Client
	imgHC      *http.Client
	imgHCProxy string

	// Cached Emby library summary (30s TTL)
	summaryMu    sync.Mutex
	summaryCache *LibrarySummary
	summaryAt    time.Time
}

func NewService(mt *metatube.Client, getSettings func() *config.RuntimeSettings, onLog func(level, msg string)) *Service {
	return &Service{
		mt:           mt,
		getSettings:  getSettings,
		onLog:        onLog,
		pendingPaths: make(map[string]struct{}),
		recentItems:  make(map[string]time.Time),
	}
}

func (s *Service) getEmbyClient() *http.Client {
	s.hcMu.Lock()
	defer s.hcMu.Unlock()
	if s.embyHC == nil {
		s.embyHC = config.NewHTTPClient("", 25*time.Second)
	}
	return s.embyHC
}

func (s *Service) getImageClient(proxyURL string) *http.Client {
	s.hcMu.Lock()
	defer s.hcMu.Unlock()
	if s.imgHC == nil || s.imgHCProxy != proxyURL {
		s.imgHC = config.NewHTTPClient(proxyURL, 20*time.Second)
		s.imgHCProxy = proxyURL
	}
	return s.imgHC
}

func (s *Service) invalidateSummaryCache() {
	s.summaryMu.Lock()
	s.summaryCache = nil
	s.summaryMu.Unlock()
}

// GetLibrarySummary queries Emby/Jellyfin for real movie coverage counts (total, multi-stills,
// local trailers, MetaTube linked) with a 30s TTL cache so Dashboard stays fast & live.
func (s *Service) GetLibrarySummary(ctx context.Context, forceRefresh bool) *LibrarySummary {
	rt := s.getSettings()
	if rt.MediaServerType == "" || strings.EqualFold(rt.MediaServerType, "none") || strings.TrimSpace(rt.MediaServerURL) == "" {
		return &LibrarySummary{Connected: false, Error: "未配置媒体服务器"}
	}

	if !forceRefresh {
		s.summaryMu.Lock()
		if s.summaryCache != nil && time.Since(s.summaryAt) < 30*time.Second {
			cp := *s.summaryCache
			s.summaryMu.Unlock()
			return &cp
		}
		s.summaryMu.Unlock()
	}

	base, key, err := requireServerConfig(rt)
	if err != nil {
		return &LibrarySummary{Connected: false, Error: err.Error()}
	}
	hc := s.getEmbyClient()

	info, err := s.TestConnection(ctx)
	if err != nil {
		return &LibrarySummary{Connected: false, Error: err.Error()}
	}

	u := fmt.Sprintf("%s/Items?Recursive=true&IncludeItemTypes=Movie&Fields=ProviderIds,BackdropImageTags,LocalTrailerCount&Limit=2000", base)
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	setAuthHeader(req, key)
	resp, err := hc.Do(req)
	if err != nil {
		return &LibrarySummary{Connected: true, ServerName: info.ServerName, Version: info.Version, Error: err.Error()}
	}
	defer resp.Body.Close()

	sum := &LibrarySummary{
		Connected:  true,
		ServerName: info.ServerName,
		Version:    info.Version,
	}
	if resp.StatusCode == http.StatusOK {
		var payload struct {
			Items            []embyMovieItem `json:"Items"`
			TotalRecordCount int             `json:"TotalRecordCount"`
		}
		if json.NewDecoder(resp.Body).Decode(&payload) == nil {
			sum.TotalMovies = payload.TotalRecordCount
			if sum.TotalMovies == 0 {
				sum.TotalMovies = len(payload.Items)
			}
			for _, it := range payload.Items {
				if len(it.BackdropImageTags) > 1 {
					sum.WithStillsCount++
				}
				if it.LocalTrailerCount > 0 {
					sum.WithTrailerCount++
				}
				for pk, pv := range it.ProviderIds {
					if strings.EqualFold(pk, "metatube") && strings.TrimSpace(pv) != "" {
						sum.WithMetaTubeCount++
						break
					}
				}
			}
		}
	}

	s.summaryMu.Lock()
	cp := *sum
	s.summaryCache = &cp
	s.summaryAt = time.Now()
	s.summaryMu.Unlock()
	return sum
}

func (s *Service) Stop() {
	s.mu.Lock()
	s.stopped = true
	if s.timer != nil {
		s.timer.Stop()
	}
	if s.trailerTimer != nil {
		s.trailerTimer.Stop()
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
	hc := s.getEmbyClient()

	// Prefer targeted path updates on Emby when paths are supplied
	if strings.EqualFold(rt.MediaServerType, "emby") && len(paths) > 0 {
		type updateItem struct {
			Path       string `json:"Path"`
			UpdateType string `json:"UpdateType"`
		}
		payload := struct {
			Updates []updateItem `json:"Updates"`
		}{}
		seen := make(map[string]bool)
		addPath := func(p string) {
			p = strings.TrimSpace(p)
			if p == "" || seen[p] {
				return
			}
			seen[p] = true
			payload.Updates = append(payload.Updates, updateItem{Path: p, UpdateType: "Created"})
		}
		for _, p := range paths {
			addPath(filepath.Dir(p))
			addPath(p)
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

func (s *Service) fetchEmbyItem(ctx context.Context, itemID string) (*embyMovieItem, error) {
	rt := s.getSettings()
	base, key, err := requireServerConfig(rt)
	if err != nil {
		return nil, err
	}
	hc := s.getEmbyClient()
	u := fmt.Sprintf("%s/Items?Ids=%s&Fields=ProviderIds,BackdropImageTags,Path,LocalTrailerCount", base, url.QueryEscape(itemID))
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	setAuthHeader(req, key)
	resp, err := hc.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("fetch emby item HTTP %d", resp.StatusCode)
	}
	var payload struct {
		Items []embyMovieItem `json:"Items"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil || len(payload.Items) == 0 {
		return nil, errors.New("emby item not found")
	}
	return &payload.Items[0], nil
}

// EnrichItemStills fetches high-res preview_images via MetaTube (with cross-source fallback)
// and uploads them directly into Emby/Jellyfin as Backdrop index 1..N (preserving Backdrop 0 cover,
// zero disk writes on read-only/STRM cloud mounts!).
func (s *Service) EnrichItemStills(ctx context.Context, itemID string, maxStills int, force bool) (int, error) {
	rt := s.getSettings()
	base, key, err := requireServerConfig(rt)
	if err != nil {
		return 0, err
	}
	if maxStills <= 0 || maxStills > 15 {
		maxStills = 8
	}
	it, err := s.fetchEmbyItem(ctx, itemID)
	if err != nil {
		return 0, err
	}
	return s.uploadStillsForEmbyItem(ctx, s.getEmbyClient(), base, key, *it, maxStills, force)
}

// EnrichLibraryStills sweeps Movies in Emby/Jellyfin that have <= 1 Backdrop and injects HD stills.
func (s *Service) EnrichLibraryStills(ctx context.Context, maxStills, limit int, force bool) (*EnrichResult, error) {
	rt := s.getSettings()
	base, key, err := requireServerConfig(rt)
	if err != nil {
		return nil, err
	}
	if maxStills <= 0 || maxStills > 15 {
		maxStills = 8
	}
	if limit <= 0 || limit > 300 {
		limit = 50
	}

	hc := s.getEmbyClient()
	u := fmt.Sprintf("%s/Items?Recursive=true&IncludeItemTypes=Movie&Fields=ProviderIds,BackdropImageTags,Path&Limit=%d", base, limit)
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	setAuthHeader(req, key)
	resp, err := hc.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("list emby movies HTTP %d", resp.StatusCode)
	}
	var payload struct {
		Items []embyMovieItem `json:"Items"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return nil, err
	}

	res := &EnrichResult{}
	for _, it := range payload.Items {
		res.Checked++
		if !force && len(it.BackdropImageTags) > 1 {
			res.Skipped++
			continue
		}
		n, err := s.uploadStillsForEmbyItem(ctx, hc, base, key, it, maxStills, force)
		if err != nil {
			res.Failures = append(res.Failures, fmt.Sprintf("%s: %v", it.Name, err))
			continue
		}
		if n == 0 {
			res.Skipped++
			continue
		}
		res.Enriched++
		res.StillsUploaded += n
	}
	return res, nil
}

func (s *Service) uploadStillsForEmbyItem(
	ctx context.Context,
	embyHC *http.Client,
	base, key string,
	it embyMovieItem,
	maxStills int,
	force bool,
) (int, error) {
	if !force && len(it.BackdropImageTags) > 1 {
		return 0, nil
	}
	rt := s.getSettings()

	// Resolve provider:id from Emby ProviderIds["MetaTube"] or by parsing item path/name
	var provider, providerID string
	if mtID := strings.TrimSpace(it.ProviderIds["MetaTube"]); mtID != "" {
		if parts := strings.SplitN(mtID, ":", 2); len(parts) == 2 {
			provider, providerID = strings.TrimSpace(parts[0]), strings.TrimSpace(parts[1])
		}
	}

	var info *metatube.MovieInfo
	if provider != "" && providerID != "" {
		if got, err := s.mt.GetMovieInfo(ctx, provider, providerID, true); err == nil {
			info = got
		}
	}

	// Fallback: parse filename/name when ProviderIds["MetaTube"] is missing or lacks stills
	var stillURLs []string
	var referer string
	if info != nil && len(info.PreviewImages) > 0 {
		stillURLs = info.PreviewImages
		referer = info.Homepage
	} else {
		candidateName := it.Path
		if candidateName == "" {
			candidateName = it.Name + ".mp4"
		}
		cleanerCfg := parser.CleanerConfig{Words: rt.CleanerWords, Regexes: rt.CleanerRegexes}
		parsed := parser.ParsePath(candidateName, cleanerCfg)
		if parsed.Number != "" {
			if hits, err := s.mt.SearchMovieWithFallback(ctx, parsed, "", "", ""); err == nil {
				for _, h := range hits {
					alt, aErr := s.mt.GetMovieInfo(ctx, h.Provider, h.ID, true)
					if aErr == nil && len(alt.PreviewImages) > 0 {
						stillURLs = alt.PreviewImages
						referer = alt.Homepage
						break
					}
				}
			}
		}
	}
	if len(stillURLs) == 0 {
		return 0, nil
	}

	imgHC := s.getImageClient(rt.ProxyURL)

	// Filter non-placeholder candidate URLs and fetch concurrently (4 workers) preserving order!
	var candidates []string
	maxFetch := maxStills + 4
	for _, rawURL := range stillURLs {
		if len(candidates) >= maxFetch {
			break
		}
		if !fsutil.IsPlaceholderImageURL(rawURL) {
			candidates = append(candidates, rawURL)
		}
	}
	if len(candidates) == 0 {
		return 0, nil
	}

	type fetchedStill struct {
		data []byte
		ct   string
		sha  string
	}
	results := make([]*fetchedStill, len(candidates))
	sem := make(chan struct{}, 4)
	var wg sync.WaitGroup
	for idx, rawURL := range candidates {
		wg.Add(1)
		go func(i int, u string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			imgReq, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
			if err != nil {
				return
			}
			imgReq.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64)")
			if referer != "" {
				imgReq.Header.Set("Referer", referer)
			}
			imgResp, err := imgHC.Do(imgReq)
			if err != nil || imgResp.StatusCode != http.StatusOK {
				if imgResp != nil {
					imgResp.Body.Close()
				}
				return
			}
			rawImg, _ := io.ReadAll(io.LimitReader(imgResp.Body, 12*1024*1024))
			ct := imgResp.Header.Get("Content-Type")
			imgResp.Body.Close()

			meta, err := fsutil.InspectImage(rawImg, 320, 180)
			if err != nil {
				return
			}
			if !strings.HasPrefix(ct, "image/") {
				ct = "image/jpeg"
			}
			results[i] = &fetchedStill{data: rawImg, ct: ct, sha: meta.SHA256}
		}(idx, rawURL)
	}
	wg.Wait()

	seenSHA := make(map[string]bool)
	uploaded := 0
	// Start at Backdrop index 1 if Backdrop 0 (main HD cover) already exists, otherwise start at 0!
	nextIdx := 1
	if len(it.BackdropImageTags) == 0 {
		nextIdx = 0
	}

	for _, f := range results {
		if uploaded >= maxStills {
			break
		}
		if f == nil || seenSHA[f.sha] {
			continue
		}
		seenSHA[f.sha] = true

		b64 := base64.StdEncoding.EncodeToString(f.data)
		upURL := fmt.Sprintf("%s/Items/%s/Images/Backdrop/%d", base, url.PathEscape(it.ID), nextIdx)
		upReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, upURL, strings.NewReader(b64))
		upReq.Header.Set("Content-Type", f.ct)
		setAuthHeader(upReq, key)
		upResp, err := embyHC.Do(upReq)
		if err != nil || upResp.StatusCode >= 400 {
			if upResp != nil {
				upResp.Body.Close()
			}
			continue
		}
		upResp.Body.Close()
		uploaded++
		nextIdx++
	}
	if uploaded > 0 {
		s.invalidateSummaryCache()
		if s.onLog != nil {
			s.onLog("info", fmt.Sprintf("emby enriched %s (%s): uploaded %d HD backdrop stills", it.Name, it.ID, uploaded))
		}
	}
	return uploaded, nil
}

// TriggerGenerateTrailersAndScan finds Emby's MetaTube "Generate Trailers" scheduled task,
// runs it to write trailers/*.strm from ProviderIds.TrailerUrl, waits for completion,
// and triggers an Emby library scan so the native Trailer button appears automatically.
func (s *Service) TriggerGenerateTrailersAndScan(ctx context.Context) (bool, error) {
	s.trailerMu.Lock()
	defer s.trailerMu.Unlock()

	rt := s.getSettings()
	if !strings.EqualFold(rt.MediaServerType, "emby") {
		return false, nil
	}
	base, key, err := requireServerConfig(rt)
	if err != nil {
		return false, err
	}
	hc := s.getEmbyClient()

	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, base+"/ScheduledTasks", nil)
	setAuthHeader(req, key)
	resp, err := hc.Do(req)
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return false, fmt.Errorf("list scheduled tasks HTTP %d", resp.StatusCode)
	}
	var tasks []struct {
		ID    string `json:"Id"`
		Name  string `json:"Name"`
		State string `json:"State"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&tasks); err != nil {
		return false, err
	}

	var taskID, taskState string
	for _, t := range tasks {
		if strings.EqualFold(strings.TrimSpace(t.Name), "Generate Trailers") {
			taskID = t.ID
			taskState = t.State
			break
		}
	}
	if taskID == "" {
		return false, nil
	}

	// Start task if idle
	if strings.EqualFold(taskState, "Idle") {
		runReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, base+"/ScheduledTasks/Running/"+url.PathEscape(taskID), nil)
		setAuthHeader(runReq, key)
		runResp, err := hc.Do(runReq)
		if err != nil {
			return false, err
		}
		runResp.Body.Close()
		if runResp.StatusCode >= 400 {
			return false, fmt.Errorf("run Generate Trailers HTTP %d", runResp.StatusCode)
		}
	}

	// Poll up to 30s until Generate Trailers finishes
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case <-ctx.Done():
			return false, ctx.Err()
		case <-time.After(2 * time.Second):
		}
		chkReq, _ := http.NewRequestWithContext(ctx, http.MethodGet, base+"/ScheduledTasks/"+url.PathEscape(taskID), nil)
		setAuthHeader(chkReq, key)
		chkResp, err := hc.Do(chkReq)
		if err != nil {
			continue
		}
		var st struct {
			State string `json:"State"`
		}
		_ = json.NewDecoder(chkResp.Body).Decode(&st)
		chkResp.Body.Close()
		if strings.EqualFold(st.State, "Idle") {
			break
		}
	}

	// Trigger Emby library scan so Emby indexes the newly created trailers/*.strm files
	if err := s.RefreshNow(ctx, nil); err != nil {
		return true, fmt.Errorf("Generate Trailers ok, but library refresh failed: %w", err)
	}
	s.invalidateSummaryCache()
	if s.onLog != nil {
		s.onLog("info", "emby auto-pipeline completed: Generate Trailers + Library Refresh triggered")
	}
	return true, nil
}

func (s *Service) scheduleTrailerPipeline() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped {
		return
	}
	debounce := 15 * time.Second
	if rt := s.getSettings(); rt != nil && rt.MediaServerDebounceSec > 0 {
		debounce = time.Duration(rt.MediaServerDebounceSec) * time.Second
	}
	if s.trailerTimer != nil {
		s.trailerTimer.Reset(debounce)
		return
	}
	s.trailerTimer = time.AfterFunc(debounce, func() {
		s.mu.Lock()
		s.trailerTimer = nil
		s.mu.Unlock()
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		if _, err := s.TriggerGenerateTrailersAndScan(ctx); err != nil && s.onLog != nil {
			s.onLog("warn", fmt.Sprintf("emby auto Generate Trailers pipeline failed: %v", err))
		}
	})
}

func (s *Service) markItemRecent(itemID string) bool {
	if itemID == "" {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	// Prune old entries
	for k, ts := range s.recentItems {
		if now.Sub(ts) > 5*time.Minute {
			delete(s.recentItems, k)
		}
	}
	if prev, ok := s.recentItems[itemID]; ok && now.Sub(prev) < 5*time.Minute {
		return true
	}
	s.recentItems[itemID] = now
	return false
}

// HandleWebhook processes Emby/Jellyfin incoming Webhook notifications (e.g. library.new).
// Guards against non-Movie items (like generated Trailer entries) to prevent feedback loops.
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
	var itemID, itemType string
	if item, ok := raw["Item"].(map[string]any); ok {
		if n, ok := item["Name"].(string); ok {
			itemName = n
		}
		if id, ok := item["Id"].(string); ok {
			itemID = id
		}
		if tp, ok := item["Type"].(string); ok {
			itemType = tp
		}
	} else if n, ok := raw["Name"].(string); ok {
		itemName = n
	}

	evLower := strings.ToLower(event)
	isNewItem := strings.Contains(evLower, "library.new") || strings.Contains(evLower, "itemadded")
	if isNewItem {
		// Strictly filter to Movie items so newly indexed Trailer/Person items never cause feedback loops!
		if itemType != "" && !strings.EqualFold(itemType, "Movie") {
			return event, itemName
		}
		if itemID != "" && s.markItemRecent(itemID) {
			return event, itemName
		}

		// 1 & 2. Inspect the newly added Emby movie ONCE:
		//   - Only upload stills if BackdropCount <= 1 (skips movies already organized by mtt with backdrop1..N.jpg!)
		//   - Only schedule Generate Trailers if LocalTrailerCount == 0 (skips movies already organized with trailers/*.strm!)
		if itemID != "" {
			go func(id string) {
				time.Sleep(3 * time.Second)
				ctx, cancel := context.WithTimeout(context.Background(), 50*time.Second)
				defer cancel()
				it, err := s.fetchEmbyItem(ctx, id)
				if err != nil {
					// Fallback if fetch failed: attempt enrich + trailer pipeline safely
					_, _ = s.EnrichItemStills(ctx, id, 8, false)
					s.scheduleTrailerPipeline()
					return
				}
				if len(it.BackdropImageTags) <= 1 {
					if base, key, cErr := requireServerConfig(s.getSettings()); cErr == nil {
						_, _ = s.uploadStillsForEmbyItem(ctx, s.getEmbyClient(), base, key, *it, 8, false)
					}
				}
				if it.LocalTrailerCount == 0 && strings.TrimSpace(it.ProviderIds["TrailerUrl"]) != "" {
					s.scheduleTrailerPipeline()
				}
			}(itemID)
		} else {
			s.scheduleTrailerPipeline()
		}

		// 3. If configured, also backfill missing actor portraits
		if s.getSettings().MediaServerAutoActorSync {
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
				defer cancel()
				_, _ = s.BackfillMissingActorAvatars(ctx, 25)
			}()
		}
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
