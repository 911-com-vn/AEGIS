// Package redact provides a shared PII redaction primitive used by the
// audit ledger and session summaries. It is a leaf package: it imports
// nothing from AEGIS, so any component can depend on it without cycles.
//
// F12 D5: the audit middleware and the node-daemon session path both
// apply Redact before persisting, so the hash chain and the Knowledge
// Plane never store raw PII. Redaction is lossy by design; a separate
// sealed store (not the ledger) is the answer if original payloads are
// ever needed for an investigation.
package redact

import "regexp"

var (
	reEmail     = regexp.MustCompile(`(?i)\b[^@\s]+@[^@\s]+\.[^@\s]+\b`)
	reIPv4      = regexp.MustCompile(`\b(?:\d{1,3}\.){3}\d{1,3}\b`)
	reIPv6      = regexp.MustCompile(`(?i)(?:\b[0-9a-f]{1,4}:){2,7}[0-9a-f]{1,4}\b|::1\b`)
	reSSN       = regexp.MustCompile(`\b\d{3}-\d{2}-\d{4}\b`)
	reCard      = regexp.MustCompile(`\b(?:\d[ -]*?){13,19}\b`)
	reAWSKey    = regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`)
	reSecret    = regexp.MustCompile(`(?i)\b(sk|rk|ghp|xai)[-_][A-Za-z0-9]{16,}\b`)
	reJWT       = regexp.MustCompile(`\beyJ[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\b`)
	reBearerTok = regexp.MustCompile(`(?i)Bearer\s+[A-Za-z0-9._-]{20,}`)

	// patterns is the ordered list Redact applies. Order matters only for
	// determinism of the replacement count; each pattern is independent.
	patterns = []*regexp.Regexp{
		reEmail, reIPv4, reIPv6, reSSN, reCard,
		reAWSKey, reSecret, reJWT, reBearerTok,
	}
)

// Blocked reports whether body contains any of the arch §19.1 PII
// patterns. Kept for back-compat with the knowledge write path.
func Blocked(body string) bool {
	for _, re := range patterns {
		if re.MatchString(body) {
			return true
		}
	}
	return false
}

// Redact replaces every PII match in body with "***" and returns the
// redacted string plus the number of replacements made. A body with no
// matches is returned unchanged with count 0.
func Redact(body string) (string, int) {
	out := body
	n := 0
	for _, re := range patterns {
		out = re.ReplaceAllStringFunc(out, func(string) string {
			n++
			return "***"
		})
	}
	return out, n
}
