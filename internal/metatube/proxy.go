package metatube

import (
	"io"
	"net/http"
	"strings"
	"time"
)

// ProxyHandler exposes /proxy/metatube/* with disk caching for /v1/images/*
// to fix Emby local HTTP image blocking and speed up repeated artwork loads.
func (c *Client) ProxyHandler(stripPrefix string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		relPath := strings.TrimPrefix(r.URL.Path, stripPrefix)
		if !strings.HasPrefix(relPath, "/") {
			relPath = "/" + relPath
		}
		// Only allow safe MetaTube API paths through proxy.
		if !strings.HasPrefix(relPath, "/v1/") && relPath != "/" && relPath != "/healthz" {
			http.Error(w, "forbidden proxy path", http.StatusForbidden)
			return
		}
		rawQuery := r.URL.RawQuery
		// Strip our internal HMAC signature parameter before forwarding upstream.
		if rawQuery != "" {
			q := r.URL.Query()
			q.Del("sig")
			rawQuery = q.Encode()
		}
		pathAndQuery := relPath
		if rawQuery != "" {
			pathAndQuery += "?" + rawQuery
		}

		isImage := strings.HasPrefix(relPath, "/v1/images/")
		if isImage && r.Method == http.MethodGet {
			if cached, ok := c.resilience.GetImageDisk(pathAndQuery); ok {
				w.Header().Set("Content-Type", "image/jpeg")
				w.Header().Set("X-MTT-Cache", "HIT")
				w.Header().Set("Cache-Control", "public, max-age=86400")
				_, _ = w.Write(cached)
				return
			}
		}

		resp, cancel, err := c.doRequest(r.Context(), "proxy", http.MethodGet, pathAndQuery, 45*time.Second)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		defer cancel()
		defer resp.Body.Close()

		for _, h := range []string{"Content-Type", "Cache-Control", "X-MetaTube-Image-Width", "X-MetaTube-Image-Height"} {
			if v := resp.Header.Get(h); v != "" {
				w.Header().Set(h, v)
			}
		}
		w.Header().Set("X-MTT-Cache", "MISS")
		w.WriteHeader(resp.StatusCode)

		if isImage && resp.StatusCode == http.StatusOK {
			data, err := io.ReadAll(io.LimitReader(resp.Body, 25*1024*1024))
			if err == nil {
				c.resilience.SetImageDisk(pathAndQuery, data)
				_, _ = w.Write(data)
			}
			return
		}
		_, _ = io.Copy(w, resp.Body)
	}
}
