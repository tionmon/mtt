package qbittorrent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/mtt-project/mtt/internal/config"
)

type TorrentInfo struct {
	Hash     string `json:"hash"`
	Name     string `json:"name"`
	SavePath string `json:"save_path"`
	Content  string `json:"content_path"`
	Category string `json:"category"`
	Tags     string `json:"tags"`
	State    string `json:"state"`
}

type TorrentFile struct {
	Name string `json:"name"`
	Size int64  `json:"size"`
}

type WebhookPayload struct {
	Hash        string `json:"hash"`
	Name        string `json:"name"`
	Category    string `json:"category"`
	SavePath    string `json:"save_path"`
	ContentPath string `json:"content_path"`
}

type Service struct {
	getSettings func() *config.RuntimeSettings
	onFiles     func(category string, paths []string, hash string) (enqueued int)
	onLog       func(level, msg string)

	mu      sync.Mutex
	hc      *http.Client
	logged  bool
	baseURL string
	stopCh  chan struct{}
}

func NewService(
	getSettings func() *config.RuntimeSettings,
	onFiles func(category string, paths []string, hash string) int,
	onLog func(level, msg string),
) *Service {
	jar, _ := cookiejar.New(nil)
	return &Service{
		getSettings: getSettings,
		onFiles:     onFiles,
		onLog:       onLog,
		hc: &http.Client{
			Jar:       jar,
			Timeout:   20 * time.Second,
			Transport: config.NewHTTPTransport(""),
		},
		stopCh: make(chan struct{}),
	}
}

func (s *Service) StartPoller() {
	go func() {
		for {
			rt := s.getSettings()
			interval := 60
			if rt.QBPollIntervalSec > 10 {
				interval = rt.QBPollIntervalSec
			}
			select {
			case <-s.stopCh:
				return
			case <-time.After(time.Duration(interval) * time.Second):
				if strings.TrimSpace(s.getSettings().QBURL) != "" {
					_, _ = s.PollOnce(context.Background())
				}
			}
		}
	}()
}

func (s *Service) Stop() {
	select {
	case <-s.stopCh:
	default:
		close(s.stopCh)
	}
}

func (s *Service) TestConnection(ctx context.Context) (string, error) {
	if err := s.ensureLogin(ctx); err != nil {
		return "", err
	}
	rt := s.getSettings()
	base := strings.TrimRight(rt.QBURL, "/")
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, base+"/api/v2/app/version", nil)
	resp, err := s.hc.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("qBittorrent HTTP %d", resp.StatusCode)
	}
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 256))
	return strings.TrimSpace(string(raw)), nil
}

// PollOnce checks completed torrents in configured category, enqueues untagged ones, and marks them with QBDoneTag.
func (s *Service) PollOnce(ctx context.Context) (int, error) {
	rt := s.getSettings()
	if strings.TrimSpace(rt.QBURL) == "" {
		return 0, errors.New("qb_url not configured")
	}
	if err := s.ensureLogin(ctx); err != nil {
		return 0, err
	}
	doneTag := strings.TrimSpace(rt.QBDoneTag)
	if doneTag == "" {
		doneTag = "mtt-done"
	}

	base := strings.TrimRight(rt.QBURL, "/")
	q := url.Values{}
	q.Set("filter", "completed")
	if strings.TrimSpace(rt.QBCategory) != "" {
		q.Set("category", strings.TrimSpace(rt.QBCategory))
	}

	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, base+"/api/v2/torrents/info?"+q.Encode(), nil)
	resp, err := s.hc.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusForbidden {
		s.resetLogin()
		return 0, errors.New("qBittorrent session expired")
	}
	if resp.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("qBittorrent list HTTP %d", resp.StatusCode)
	}

	var torrents []TorrentInfo
	if err := json.NewDecoder(resp.Body).Decode(&torrents); err != nil {
		return 0, err
	}

	totalEnqueued := 0
	for _, tr := range torrents {
		if hasTag(tr.Tags, doneTag) {
			continue
		}
		files, err := s.fetchTorrentFiles(ctx, base, tr.Hash)
		if err != nil {
			continue
		}
		var fullPaths []string
		for _, f := range files {
			fullPaths = append(fullPaths, filepath.Join(tr.SavePath, filepath.FromSlash(f.Name)))
		}
		if len(fullPaths) == 0 && tr.Content != "" {
			fullPaths = append(fullPaths, tr.Content)
		}
		if s.onFiles != nil && len(fullPaths) > 0 {
			n := s.onFiles(tr.Category, fullPaths, tr.Hash)
			if n > 0 {
				totalEnqueued += n
				_ = s.addTag(ctx, base, tr.Hash, doneTag)
				if s.onLog != nil {
					s.onLog("info", fmt.Sprintf("qBittorrent polled %q -> enqueued %d files, tagged %s", tr.Name, n, doneTag))
				}
			}
		}
	}
	return totalEnqueued, nil
}

// HandleWebhook processes an instant completion callback from qBittorrent.
func (s *Service) HandleWebhook(ctx context.Context, p WebhookPayload) int {
	var paths []string
	if strings.TrimSpace(p.ContentPath) != "" {
		paths = append(paths, strings.TrimSpace(p.ContentPath))
	} else if strings.TrimSpace(p.SavePath) != "" && strings.TrimSpace(p.Name) != "" {
		paths = append(paths, filepath.Join(p.SavePath, p.Name))
	}
	if len(paths) == 0 || s.onFiles == nil {
		return 0
	}
	n := s.onFiles(p.Category, paths, p.Hash)
	if n > 0 && p.Hash != "" {
		rt := s.getSettings()
		if strings.TrimSpace(rt.QBURL) != "" {
			doneTag := strings.TrimSpace(rt.QBDoneTag)
			if doneTag == "" {
				doneTag = "mtt-done"
			}
			if err := s.ensureLogin(ctx); err == nil {
				_ = s.addTag(ctx, strings.TrimRight(rt.QBURL, "/"), p.Hash, doneTag)
			}
		}
	}
	return n
}

func (s *Service) ensureLogin(ctx context.Context) error {
	rt := s.getSettings()
	base := strings.TrimRight(strings.TrimSpace(rt.QBURL), "/")
	if base == "" {
		return errors.New("qb_url is empty")
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.logged && s.baseURL == base {
		return nil
	}
	form := url.Values{}
	form.Set("username", rt.QBUsername)
	form.Set("password", rt.QBPassword)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/api/v2/auth/login", strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Referer", base)
	resp, err := s.hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 256))
	if resp.StatusCode != http.StatusOK || strings.Contains(strings.ToLower(string(body)), "fails") {
		return fmt.Errorf("qBittorrent login failed (%d): %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	s.logged = true
	s.baseURL = base
	return nil
}

func (s *Service) resetLogin() {
	s.mu.Lock()
	s.logged = false
	s.mu.Unlock()
}

func (s *Service) fetchTorrentFiles(ctx context.Context, base, hash string) ([]TorrentFile, error) {
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, base+"/api/v2/torrents/files?hash="+url.QueryEscape(hash), nil)
	resp, err := s.hc.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	var out []TorrentFile
	err = json.NewDecoder(resp.Body).Decode(&out)
	return out, err
}

func (s *Service) addTag(ctx context.Context, base, hash, tag string) error {
	form := url.Values{}
	form.Set("hashes", hash)
	form.Set("tags", tag)
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, base+"/api/v2/torrents/addTags", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := s.hc.Do(req)
	if err != nil {
		return err
	}
	resp.Body.Close()
	return nil
}

func hasTag(tagsCSV, target string) bool {
	for _, t := range strings.Split(tagsCSV, ",") {
		if strings.EqualFold(strings.TrimSpace(t), target) {
			return true
		}
	}
	return false
}
