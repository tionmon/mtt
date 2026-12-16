package server

import (
	"net/url"
	"regexp"
	"strings"

	"github.com/mtt-project/mtt/internal/config"
)

var (
	reIPv4       = regexp.MustCompile(`\b(?:\d{1,3}\.){3}\d{1,3}(?::\d{1,5})?\b`)
	reBearerTok  = regexp.MustCompile(`(?i)(bearer\s+|api[_-]?key[=:\s]+|token[=:\s]+|sig=)([a-zA-Z0-9._\-]{6,})`)
	reCredURL    = regexp.MustCompile(`(https?|socks5h?)://([^:@\s]+):([^@\s]+)@`)
)

// SanitizeDiagnosticText strips secrets, API keys, passwords, proxy credentials,
// IP addresses, and private hostnames so diagnostic logs can be safely shared.
func SanitizeDiagnosticText(input string, rt *config.RuntimeSettings, extraSecrets ...string) string {
	out := input

	// 1. Replace exact configured secrets first
	secrets := append([]string{}, extraSecrets...)
	if rt != nil {
		secrets = append(secrets,
			rt.MetaTubeToken,
			rt.TranslateOpenAIKey,
			rt.TranslateDeepLKey,
			rt.TranslateGoogleKey,
			rt.TranslateBaiduAppKey,
			rt.SubtitleGitHubToken,
			rt.MediaServerAPIKey,
			rt.QBPassword,
		)
		for _, ch := range rt.NotifyChannels {
			secrets = append(secrets, ch.Token, ch.Endpoint)
		}
		// Redact custom private hosts configured in settings
		for _, rawURL := range []string{rt.MetaTubeURL, rt.PublicBaseURL, rt.MediaServerURL, rt.QBURL, rt.ProxyURL} {
			if u, err := url.Parse(strings.TrimSpace(rawURL)); err == nil && u.Host != "" {
				host := u.Hostname()
				if host != "" && host != "localhost" && host != "127.0.0.1" {
					out = strings.ReplaceAll(out, host, "[REDACTED_HOST]")
				}
			}
		}
	}

	for _, sec := range secrets {
		sec = strings.TrimSpace(sec)
		if len(sec) >= 4 {
			out = strings.ReplaceAll(out, sec, "[REDACTED_SECRET]")
		}
	}

	// 2. Pattern-based redaction
	out = reCredURL.ReplaceAllString(out, `$1://[REDACTED_USER]:[REDACTED_PASS]@`)
	out = reBearerTok.ReplaceAllString(out, `$1[REDACTED_SECRET]`)
	out = reIPv4.ReplaceAllString(out, `[REDACTED_IP]`)

	return out
}
