package config

import (
	"context"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"golang.org/x/net/proxy"
)

// IsInternalHost reports whether host is loopback, private RFC1918/ULA IP,
// or a dotless Docker/container short service name (e.g. "metatube", "emby").
func IsInternalHost(host string) bool {
	h := strings.TrimSpace(strings.ToLower(host))
	if h == "" {
		return true
	}
	if stripped, _, err := net.SplitHostPort(h); err == nil {
		h = stripped
	}
	h = strings.Trim(h, "[]")
	if h == "localhost" || strings.HasSuffix(h, ".local") || strings.HasSuffix(h, ".internal") {
		return true
	}
	if ip := net.ParseIP(h); ip != nil {
		return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast()
	}
	// Docker service short names contain no dot (e.g., metatube, emby, qbittorrent).
	return !strings.Contains(h, ".")
}

// NewHTTPTransport creates an http.Transport supporting HTTP/HTTPS/SOCKS5 proxies
// while automatically bypassing the proxy for internal LAN and Docker short hostnames.
func NewHTTPTransport(proxyRaw string) *http.Transport {
	baseDialer := &net.Dialer{
		Timeout:   20 * time.Second,
		KeepAlive: 30 * time.Second,
	}

	tr := &http.Transport{
		DialContext:           baseDialer.DialContext,
		MaxIdleConns:          64,
		MaxIdleConnsPerHost:   16,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   15 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
		ForceAttemptHTTP2:     true,
	}

	raw := strings.TrimSpace(proxyRaw)
	if raw == "" {
		return tr
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return tr
	}

	scheme := strings.ToLower(u.Scheme)
	switch scheme {
	case "http", "https":
		tr.Proxy = func(req *http.Request) (*url.URL, error) {
			if req != nil && req.URL != nil && IsInternalHost(req.URL.Hostname()) {
				return nil, nil
			}
			return u, nil
		}
	case "socks5", "socks5h":
		var auth *proxy.Auth
		if u.User != nil {
			pw, _ := u.User.Password()
			auth = &proxy.Auth{
				User:     u.User.Username(),
				Password: pw,
			}
		}
		socksDialer, err := proxy.SOCKS5("tcp", u.Host, auth, baseDialer)
		if err != nil {
			return tr
		}
		tr.Proxy = nil
		tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, _, splitErr := net.SplitHostPort(addr)
			if splitErr == nil && IsInternalHost(host) {
				return baseDialer.DialContext(ctx, network, addr)
			}
			if cd, ok := socksDialer.(proxy.ContextDialer); ok {
				return cd.DialContext(ctx, network, addr)
			}
			return socksDialer.Dial(network, addr)
		}
	}
	return tr
}

// NewHTTPClient builds an HTTP client with smart internal-bypass proxy transport.
func NewHTTPClient(proxyRaw string, timeout time.Duration) *http.Client {
	return &http.Client{
		Transport: NewHTTPTransport(proxyRaw),
		Timeout:   timeout,
	}
}
