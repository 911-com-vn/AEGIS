package redact

import (
	"net/url"
	"regexp"
	"strings"
)

var urlPattern = regexp.MustCompile(`https?://[^\s<>)"'\]]+`)

// isPrivateOrInventedHost reports whether host looks like a loopback, link-local,
// RFC1918 private IP, or non-public internal hostname that agents often invent.
func isPrivateOrInventedHost(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	if h == "" {
		return false
	}
	if h == "localhost" || h == "127.0.0.1" || h == "0.0.0.0" || h == "::1" || h == "host.docker.internal" {
		return true
	}
	if strings.HasSuffix(h, ".local") || strings.HasSuffix(h, ".internal") || strings.HasSuffix(h, ".localhost") {
		return true
	}
	if strings.HasPrefix(h, "10.") || strings.HasPrefix(h, "192.168.") || strings.HasPrefix(h, "169.254.") {
		return true
	}
	return false
}

// ScrubInventedHostLinks neutralizes fabricated local/internal URLs from agent
// output unless the host is explicitly present in allowedHosts (#5).
func ScrubInventedHostLinks(text string, allowedHosts []string) (string, int) {
	allowed := make(map[string]bool, len(allowedHosts))
	for _, h := range allowedHosts {
		allowed[strings.ToLower(strings.TrimSpace(h))] = true
	}
	replaced := 0
	out := urlPattern.ReplaceAllStringFunc(text, func(raw string) string {
		u, err := url.Parse(raw)
		if err != nil {
			return raw
		}
		host := strings.ToLower(u.Hostname())
		if allowed[host] {
			return raw
		}
		if isPrivateOrInventedHost(host) {
			replaced++
			return "[redacted-internal-link]"
		}
		return raw
	})
	return out, replaced
}

// RedactPrincipalIdentity scrubs sensitive emails and bearer/provider tokens
// from agent traces and outbound summaries (#5).
func RedactPrincipalIdentity(text string, emails, secrets []string) string {
	out := text
	for _, s := range secrets {
		if len(s) >= 8 {
			out = strings.ReplaceAll(out, s, "[redacted-secret]")
		}
	}
	for _, e := range emails {
		em := strings.TrimSpace(e)
		if em != "" {
			out = strings.ReplaceAll(out, em, "[redacted-email]")
		}
	}
	return out
}
