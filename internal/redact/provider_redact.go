package redact

import (
	"regexp"
	"strings"
)

// F17-Δ7 #45: Redact provider tokens, GitHub PATs, Bearer headers, and secret
// config values from logs and API responses (adapted from OpenBot redaction tests).

var (
	reProviderSecret = regexp.MustCompile(`(?i)\b(sk-(?:proj-)?[A-Za-z0-9_-]{12,}|ghp_[A-Za-z0-9]{20,}|github_pat_[A-Za-z0-9_]{20,}|AIza[0-9A-Za-z_-]{20,})\b`)
	reBearerToken    = regexp.MustCompile(`(?i)(bearer\s+)[A-Za-z0-9._\-]{8,}`)
)

func ScrubProviderSecrets(input string) string {
	s := reProviderSecret.ReplaceAllString(input, "[REDACTED]")
	s = reBearerToken.ReplaceAllString(s, "${1}[REDACTED]")
	return s
}

func ScrubSecretMap(m map[string]string) map[string]string {
	if len(m) == 0 {
		return nil
	}
	out := make(map[string]string, len(m))
	for k, v := range m {
		low := strings.ToLower(k)
		if strings.Contains(low, "token") || strings.Contains(low, "secret") || strings.Contains(low, "key") || strings.Contains(low, "authorization") {
			out[k] = "[REDACTED]"
		} else {
			out[k] = ScrubProviderSecrets(v)
		}
	}
	return out
}
