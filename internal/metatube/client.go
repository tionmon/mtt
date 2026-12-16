package metatube

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mtt-project/mtt/internal/config"
	"github.com/mtt-project/mtt/internal/db"
	"github.com/mtt-project/mtt/internal/parser"
	"golang.org/x/sync/singleflight"
)

type apiEnvelope[T any] struct {
	Data  T `json:"data"`
	Error *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error,omitempty"`
}

type Client struct {
	mu         sync.RWMutex
	baseURL    string
	token      string
	proxyURL   string
	httpClient *http.Client
	store      *db.Store
	resilience *ResilienceManager
	sf         singleflight.Group
}

func NewClient(baseURL, token, proxyURL string, store *db.Store, rm *ResilienceManager) *Client {
	c := &Client{
		store:      store,
		resilience: rm,
	}
	c.Reconfigure(baseURL, token, proxyURL)
	return c
}

func (c *Client) Reconfigure(baseURL, token, proxyURL string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	c.token = strings.TrimSpace(token)
	c.proxyURL = strings.TrimSpace(proxyURL)
	// Internal MetaTube hosts automatically bypass proxy via config.NewHTTPClient.
	c.httpClient = config.NewHTTPClient(c.proxyURL, 45*time.Second)
}

func (c *Client) BaseURL() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.baseURL
}

func (c *Client) Token() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.token
}

func (c *Client) Resilience() *ResilienceManager { return c.resilience }

func (c *Client) doRequest(ctx context.Context, scope, method, pathAndQuery string, timeout time.Duration) (*http.Response, context.CancelFunc, error) {
	if rem, limited := c.resilience.CheckBackoff(scope); limited {
		return nil, func() {}, fmt.Errorf("rate limited on %s, retry after %s", scope, rem.Round(time.Second))
	}

	c.mu.RLock()
	base := c.baseURL
	tok := c.token
	hc := c.httpClient
	c.mu.RUnlock()

	if base == "" {
		return nil, func() {}, errors.New("metatube server URL is not configured")
	}

	reqCtx := ctx
	cancel := func() {}
	if timeout > 0 {
		reqCtx, cancel = context.WithTimeout(ctx, timeout)
	}

	req, err := http.NewRequestWithContext(reqCtx, method, base+pathAndQuery, nil)
	if err != nil {
		cancel()
		return nil, func() {}, err
	}
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	req.Header.Set("Accept", "application/json, */*")

	resp, err := hc.Do(req)
	if err != nil {
		cancel()
		return nil, func() {}, err
	}
	if resp.StatusCode == http.StatusTooManyRequests {
		c.resilience.RecordRetryAfter(scope, resp.Header.Get("Retry-After"), 20)
	}
	return resp, cancel, nil
}

// Health probes GET / (universally supported by v1.4.1 and newer) and reports version & latency.
func (c *Client) Health(ctx context.Context) (*AppInfo, error) {
	start := time.Now()
	resp, cancel, err := c.doRequest(ctx, "system", http.MethodGet, "/", 8*time.Second)
	if err != nil {
		return nil, err
	}
	defer cancel()
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("metatube health HTTP %d", resp.StatusCode)
	}
	var env apiEnvelope[AppInfo]
	if err := json.NewDecoder(resp.Body).Decode(&env); err != nil {
		return nil, err
	}
	env.Data.LatencyMs = time.Since(start).Milliseconds()
	return &env.Data, nil
}

// Providers fetches and caches the registered movie and actor providers.
func (c *Client) Providers(ctx context.Context) (*ProvidersData, error) {
	var cached ProvidersData
	if c.resilience.GetJSON("metadata", "providers", &cached) {
		return &cached, nil
	}
	v, err, _ := c.sf.Do("providers", func() (any, error) {
		resp, cancel, err := c.doRequest(ctx, "metadata", http.MethodGet, "/v1/providers", 15*time.Second)
		if err != nil {
			return nil, err
		}
		defer cancel()
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("providers HTTP %d", resp.StatusCode)
		}
		var env apiEnvelope[ProvidersData]
		if err := json.NewDecoder(resp.Body).Decode(&env); err != nil {
			return nil, err
		}
		c.resilience.SetJSON("metadata", "providers", env.Data, 30*time.Minute)
		return &env.Data, nil
	})
	if err != nil {
		return nil, err
	}
	return v.(*ProvidersData), nil
}

// SearchMovies calls GET /v1/movies/search.
func (c *Client) SearchMovies(ctx context.Context, q, provider string, fallback bool) ([]MovieSearchResult, error) {
	params := url.Values{}
	params.Set("q", q)
	if strings.TrimSpace(provider) != "" {
		params.Set("provider", strings.TrimSpace(provider))
	}
	params.Set("fallback", strconv.FormatBool(fallback))
	cacheKey := "msearch:" + params.Encode()

	var cached []MovieSearchResult
	if c.resilience.GetJSON("metadata", cacheKey, &cached) {
		return cached, nil
	}

	v, err, _ := c.sf.Do(cacheKey, func() (any, error) {
		resp, cancel, err := c.doRequest(ctx, "metadata", http.MethodGet, "/v1/movies/search?"+params.Encode(), 40*time.Second)
		if err != nil {
			return nil, err
		}
		defer cancel()
		defer resp.Body.Close()
		if resp.StatusCode == http.StatusNotFound {
			return []MovieSearchResult{}, nil
		}
		if resp.StatusCode != http.StatusOK {
			body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
			return nil, fmt.Errorf("search HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
		}
		var env apiEnvelope[[]MovieSearchResult]
		if err := json.NewDecoder(resp.Body).Decode(&env); err != nil {
			return nil, err
		}
		if len(env.Data) > 0 {
			// Positive results cached for 20 minutes; empty results NOT cached.
			c.resilience.SetJSON("metadata", cacheKey, env.Data, 20*time.Minute)
		}
		return env.Data, nil
	})
	if err != nil {
		return nil, err
	}
	return v.([]MovieSearchResult), nil
}

// SearchMovieWithFallback handles:
// 1. Direct detail URL override (skips pre-check number guard and backfills from result)
// 2. Multi-variant fallback codes (maker prefix <-> short, zero trim <-> 3-digit pad)
// 3. Optional comma-separated provider filter & priority sorting
// 4. Strict number consistency validation to prevent fuzzy cross-movie pollution
func (c *Client) SearchMovieWithFallback(ctx context.Context, parsed parser.ParseResult, manualNumber, overrideURL, providerFilter string) ([]MovieSearchResult, error) {
	allowedOrder := parseProviderFilter(providerFilter)

	// Path 1: Direct detail page URL override (skips number parsing requirement).
	if strings.TrimSpace(overrideURL) != "" {
		results, err := c.SearchMovies(ctx, strings.TrimSpace(overrideURL), "", true)
		if err != nil {
			return nil, err
		}
		return filterAndSortResults(results, allowedOrder), nil
	}

	var candidates []string
	if strings.TrimSpace(manualNumber) != "" {
		candidates = parser.BuildFallbackCodes(strings.TrimSpace(manualNumber), "")
	} else {
		candidates = parsed.FallbackCodes
		if len(candidates) == 0 && parsed.Number != "" {
			candidates = []string{parsed.Number}
		}
	}
	if len(candidates) == 0 {
		return nil, errors.New("unable to determine movie number; specify manual number or detail URL")
	}

	var lastErr error
	for _, code := range candidates {
		// If provider filter specifies single or few providers, search general first then filter.
		results, err := c.SearchMovies(ctx, code, "", true)
		if err != nil {
			lastErr = err
			continue
		}
		filtered := filterAndSortResults(results, allowedOrder)
		var matched []MovieSearchResult
		for _, r := range filtered {
			if parser.NumbersMatch(code, r.Number) {
				matched = append(matched, r)
			}
		}
		if len(matched) > 0 {
			return matched, nil
		}
	}
	if lastErr != nil {
		return nil, lastErr
	}
	return nil, fmt.Errorf("no matching movie found for candidates %v", candidates)
}

// GetMovieInfo calls GET /v1/movies/{provider}/{id}.
func (c *Client) GetMovieInfo(ctx context.Context, provider, id string, lazy bool) (*MovieInfo, error) {
	path := fmt.Sprintf("/v1/movies/%s/%s?lazy=%t", url.PathEscape(provider), url.PathEscape(id), lazy)
	cacheKey := "minfo:" + strings.ToLower(provider) + ":" + id
	if lazy {
		var cached MovieInfo
		if c.resilience.GetJSON("metadata", cacheKey, &cached) {
			return &cached, nil
		}
	}
	v, err, _ := c.sf.Do(cacheKey+":"+strconv.FormatBool(lazy), func() (any, error) {
		resp, cancel, err := c.doRequest(ctx, "metadata", http.MethodGet, path, 40*time.Second)
		if err != nil {
			return nil, err
		}
		defer cancel()
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
			return nil, fmt.Errorf("movie info %s:%s HTTP %d: %s", provider, id, resp.StatusCode, strings.TrimSpace(string(body)))
		}
		var env apiEnvelope[MovieInfo]
		if err := json.NewDecoder(resp.Body).Decode(&env); err != nil {
			return nil, err
		}
		c.resilience.SetJSON("metadata", cacheKey, env.Data, 6*time.Hour)
		return &env.Data, nil
	})
	if err != nil {
		return nil, err
	}
	return v.(*MovieInfo), nil
}

// SearchActors calls GET /v1/actors/search.
func (c *Client) SearchActors(ctx context.Context, name string) ([]ActorSearchResult, error) {
	params := url.Values{}
	params.Set("q", name)
	params.Set("fallback", "true")
	cacheKey := "asearch:" + name
	var cached []ActorSearchResult
	if c.resilience.GetJSON("metadata", cacheKey, &cached) {
		return cached, nil
	}
	resp, cancel, err := c.doRequest(ctx, "metadata", http.MethodGet, "/v1/actors/search?"+params.Encode(), 30*time.Second)
	if err != nil {
		return nil, err
	}
	defer cancel()
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return []ActorSearchResult{}, nil
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("actor search HTTP %d", resp.StatusCode)
	}
	var env apiEnvelope[[]ActorSearchResult]
	if err := json.NewDecoder(resp.Body).Decode(&env); err != nil {
		return nil, err
	}
	if len(env.Data) > 0 {
		c.resilience.SetJSON("metadata", cacheKey, env.Data, 24*time.Hour)
	}
	return env.Data, nil
}

// GetActorInfo calls GET /v1/actors/{provider}/{id}.
func (c *Client) GetActorInfo(ctx context.Context, provider, id string, lazy bool) (*ActorInfo, error) {
	path := fmt.Sprintf("/v1/actors/%s/%s?lazy=%t", url.PathEscape(provider), url.PathEscape(id), lazy)
	resp, cancel, err := c.doRequest(ctx, "metadata", http.MethodGet, path, 30*time.Second)
	if err != nil {
		return nil, err
	}
	defer cancel()
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("actor info HTTP %d", resp.StatusCode)
	}
	var env apiEnvelope[ActorInfo]
	if err := json.NewDecoder(resp.Body).Decode(&env); err != nil {
		return nil, err
	}
	return &env.Data, nil
}

// FetchImage calls GET /v1/images/{kind}/{provider}/{id} (kind: primary | thumb | backdrop).
func (c *Client) FetchImage(ctx context.Context, kind, provider, id string, opts ImageOptions) (*ImageResult, error) {
	q := url.Values{}
	if opts.URL != "" {
		q.Set("url", opts.URL)
	}
	if kind == "primary" && opts.Ratio > 0 {
		q.Set("ratio", strconv.FormatFloat(opts.Ratio, 'f', 4, 64))
	}
	if opts.Pos >= 0 && opts.Pos <= 1 {
		q.Set("pos", strconv.FormatFloat(opts.Pos, 'f', 4, 64))
	}
	if opts.Auto {
		q.Set("auto", "true")
	}
	if opts.Badge != "" {
		q.Set("badge", opts.Badge)
	}
	if opts.Quality > 0 && opts.Quality <= 100 {
		q.Set("quality", strconv.Itoa(opts.Quality))
	}
	path := fmt.Sprintf("/v1/images/%s/%s/%s", url.PathEscape(kind), url.PathEscape(provider), url.PathEscape(id))
	if encoded := q.Encode(); encoded != "" {
		path += "?" + encoded
	}

	resp, cancel, err := c.doRequest(ctx, "images", http.MethodGet, path, 45*time.Second)
	if err != nil {
		return nil, err
	}
	defer cancel()
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("image %s %s:%s HTTP %d", kind, provider, id, resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 25*1024*1024))
	if err != nil {
		return nil, err
	}
	w, _ := strconv.Atoi(resp.Header.Get("X-MetaTube-Image-Width"))
	h, _ := strconv.Atoi(resp.Header.Get("X-MetaTube-Image-Height"))
	return &ImageResult{
		Data:        data,
		ContentType: resp.Header.Get("Content-Type"),
		Width:       w,
		Height:      h,
	}, nil
}

// Translate translates text using SQLite translation_cache + singleflight dedup + primary/fallback engines,
// validating non-empty output so thinking models or transient errors never wipe original text.
func (c *Client) Translate(ctx context.Context, text, from, to string, rt *config.RuntimeSettings, forceRefresh bool) (string, string, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return "", "", nil
	}
	if from == "" {
		from = "auto"
	}
	if to == "" {
		to = rt.TranslateTargetLang
		if to == "" {
			to = "zh-CN"
		}
	}

	engines := []string{}
	if e := strings.TrimSpace(rt.TranslatePrimaryEngine); e != "" {
		engines = append(engines, e)
	}
	if e := strings.TrimSpace(rt.TranslateFallbackEngine); e != "" && !strings.EqualFold(e, rt.TranslatePrimaryEngine) {
		engines = append(engines, e)
	}
	if len(engines) == 0 {
		engines = []string{"googlefree"}
	}

	var lastErr error
	for _, engine := range engines {
		cacheKey := db.TranslationCacheKey(engine, from, to, text)
		if !forceRefresh && c.store != nil {
			if cached, ok := c.store.GetTranslationCache(cacheKey); ok {
				return cached, engine + " (cache)", nil
			}
		}

		v, err, _ := c.sf.Do("tr:"+cacheKey, func() (any, error) {
			return c.callTranslateAPI(ctx, engine, text, from, to, rt)
		})
		if err != nil {
			lastErr = err
			continue
		}
		translated := stripThinkingTags(strings.TrimSpace(v.(string)))
		if translated == "" {
			lastErr = fmt.Errorf("translate engine %s returned empty result", engine)
			continue
		}
		if c.store != nil {
			_ = c.store.SetTranslationCache(cacheKey, engine, from, to, text, translated)
		}
		return translated, engine, nil
	}
	return "", "", lastErr
}

func (c *Client) callTranslateAPI(ctx context.Context, engine, text, from, to string, rt *config.RuntimeSettings) (string, error) {
	q := url.Values{}
	q.Set("q", text)
	q.Set("from", from)
	q.Set("to", to)
	q.Set("engine", engine)

	switch strings.ToLower(engine) {
	case "openai":
		if rt.TranslateOpenAIKey != "" {
			q.Set("openai-api-key", rt.TranslateOpenAIKey)
		}
		if rt.TranslateOpenAIURL != "" {
			q.Set("openai-api-url", rt.TranslateOpenAIURL)
		}
		if rt.TranslateOpenAIModel != "" {
			q.Set("openai-model", rt.TranslateOpenAIModel)
		}
		if rt.TranslateOpenAIPrompt != "" {
			q.Set("openai-prompt", rt.TranslateOpenAIPrompt)
		}
	case "deepl":
		if rt.TranslateDeepLKey != "" {
			q.Set("deepl-api-key", rt.TranslateDeepLKey)
		}
		if rt.TranslateDeepLURL != "" {
			q.Set("deepl-api-url", rt.TranslateDeepLURL)
		}
	case "google":
		if rt.TranslateGoogleKey != "" {
			q.Set("google-api-key", rt.TranslateGoogleKey)
		}
	case "baidu":
		if rt.TranslateBaiduAppID != "" {
			q.Set("baidu-app-id", rt.TranslateBaiduAppID)
		}
		if rt.TranslateBaiduAppKey != "" {
			q.Set("baidu-app-key", rt.TranslateBaiduAppKey)
		}
	}

	timeout := time.Duration(rt.TranslateTimeoutSec) * time.Second
	if timeout <= 0 {
		timeout = 60 * time.Second
	}

	resp, cancel, err := c.doRequest(ctx, "translations", http.MethodGet, "/v1/translate?"+q.Encode(), timeout)
	if err != nil {
		return "", err
	}
	defer cancel()
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return "", fmt.Errorf("translate %s HTTP %d: %s", engine, resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var env apiEnvelope[TranslateResult]
	if err := json.NewDecoder(resp.Body).Decode(&env); err != nil {
		return "", err
	}
	return env.Data.TranslatedText, nil
}

func stripThinkingTags(s string) string {
	for {
		start := strings.Index(strings.ToLower(s), "<think>")
		end := strings.Index(strings.ToLower(s), "</think>")
		if start >= 0 && end > start {
			s = strings.TrimSpace(s[:start] + s[end+len("</think>"):])
			continue
		}
		break
	}
	return strings.TrimSpace(s)
}

func parseProviderFilter(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	var out []string
	for _, p := range parts {
		if t := strings.TrimSpace(p); t != "" {
			out = append(out, strings.ToLower(t))
		}
	}
	return out
}

func filterAndSortResults(results []MovieSearchResult, allowedOrder []string) []MovieSearchResult {
	if len(allowedOrder) == 0 {
		return results
	}
	rank := make(map[string]int, len(allowedOrder))
	for i, p := range allowedOrder {
		rank[p] = i
	}
	var filtered []MovieSearchResult
	for _, r := range results {
		if _, ok := rank[strings.ToLower(r.Provider)]; ok {
			filtered = append(filtered, r)
		}
	}
	// Stable insertion sort by configured priority order
	for i := 1; i < len(filtered); i++ {
		for j := i; j > 0 && rank[strings.ToLower(filtered[j].Provider)] < rank[strings.ToLower(filtered[j-1].Provider)]; j-- {
			filtered[j], filtered[j-1] = filtered[j-1], filtered[j]
		}
	}
	return filtered
}
