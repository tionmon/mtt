package preview

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/mtt-project/mtt/internal/config"
	"github.com/mtt-project/mtt/internal/parser"
)

type SheetResult struct {
	Source    string   `json:"source"`
	PageURL   string   `json:"page_url"`
	ImageURLs []string `json:"image_urls"`
}

// Service implements optional WebUI-only 3-source preview sheet lookup (javfree / projectjav / javstore).
// Disabled by default (rt.PreviewSheetEnabled = false). Never writes to disk or Emby.
// Strictly verifies normalized movie number on detail page before returning images.
type Service struct {
	getSettings func() *config.RuntimeSettings
}

func NewService(getSettings func() *config.RuntimeSettings) *Service {
	return &Service{getSettings: getSettings}
}

var (
	reHref   = regexp.MustCompile(`(?i)href=["'](https?://[^"']+)["']`)
	reImgSrc = regexp.MustCompile(`(?i)(?:src|data-src|href)=["'](https?://[^"']+\.(?:jpg|jpeg|png|webp)(?:\?[^"']*)?)["']`)
)

func (s *Service) Lookup(ctx context.Context, number string) ([]SheetResult, error) {
	rt := s.getSettings()
	if !rt.PreviewSheetEnabled {
		return nil, errors.New("preview sheet lookup is disabled in settings")
	}
	norm := strings.ToUpper(strings.TrimSpace(number))
	if norm == "" {
		return nil, errors.New("number is required")
	}

	hc := config.NewHTTPClient(rt.ProxyURL, 15*time.Second)
	sources := []struct {
		name      string
		searchURL string
	}{
		{name: "javfree", searchURL: "https://javfree.me/?s=" + url.QueryEscape(norm)},
		{name: "projectjav", searchURL: "https://projectjav.com/?s=" + url.QueryEscape(norm)},
		{name: "javstore", searchURL: "https://javstore.net/search/" + url.PathEscape(norm) + ".html"},
	}

	var results []SheetResult
	for _, src := range sources {
		res, err := fetchAndVerifySheet(ctx, hc, src.name, src.searchURL, norm)
		if err == nil && res != nil && len(res.ImageURLs) > 0 {
			results = append(results, *res)
		}
	}
	return results, nil
}

func fetchAndVerifySheet(ctx context.Context, hc *http.Client, source, searchURL, wantNumber string) (*SheetResult, error) {
	html, err := getHTML(ctx, hc, searchURL)
	if err != nil {
		return nil, err
	}

	// Find candidate detail link containing normalized number
	var detailURL string
	wantCompact := strings.ReplaceAll(strings.ToUpper(wantNumber), "-", "")
	for _, m := range reHref.FindAllStringSubmatch(html, -1) {
		link := m[1]
		upper := strings.ToUpper(link)
		if strings.Contains(upper, wantNumber) || strings.Contains(strings.ReplaceAll(upper, "-", ""), wantCompact) {
			if !strings.Contains(upper, "?S=") && !strings.Contains(upper, "/SEARCH/") {
				detailURL = link
				break
			}
		}
	}
	if detailURL == "" {
		return nil, fmt.Errorf("no matching detail link on %s", source)
	}

	detailHTML, err := getHTML(ctx, hc, detailURL)
	if err != nil {
		return nil, err
	}
	// Strict detail-page number verification to avoid returning wrong movies!
	if !detailPageMatchesNumber(detailHTML, wantNumber) {
		return nil, fmt.Errorf("detail page on %s failed strict number match", source)
	}

	seen := make(map[string]bool)
	var imgs []string
	for _, m := range reImgSrc.FindAllStringSubmatch(detailHTML, -1) {
		u := strings.TrimSpace(m[1])
		lu := strings.ToLower(u)
		if seen[u] || strings.Contains(lu, "logo") || strings.Contains(lu, "avatar") || strings.Contains(lu, "banner") || strings.Contains(lu, "icon") {
			continue
		}
		seen[u] = true
		imgs = append(imgs, u)
		if len(imgs) >= 6 {
			break
		}
	}
	if len(imgs) == 0 {
		return nil, errors.New("no preview sheet images found")
	}
	return &SheetResult{Source: source, PageURL: detailURL, ImageURLs: imgs}, nil
}

func detailPageMatchesNumber(html, wantNumber string) bool {
	upper := strings.ToUpper(html)
	if strings.Contains(upper, strings.ToUpper(wantNumber)) {
		return true
	}
	// Extract title tag and test normalized match
	start := strings.Index(upper, "<TITLE>")
	end := strings.Index(upper, "</TITLE>")
	if start >= 0 && end > start+7 {
		title := html[start+7 : end]
		parsed := parser.ParsePath(title+".mp4", parser.DefaultCleanerConfig())
		return parser.NumbersMatch(parsed.Number, wantNumber)
	}
	return false
}

func getHTML(ctx context.Context, hc *http.Client, rawURL string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36")
	resp, err := hc.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 2*1024*1024))
	if err != nil {
		return "", err
	}
	return string(raw), nil
}
