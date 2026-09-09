package knowledge

// Deprecated: the PII patterns and Blocked predicate here are superseded
// by the shared internal/redact package (F12 D5). This file is kept for
// back-compat with the knowledge write path; new callers should use
// redact.Redact / redact.Blocked.

import "regexp"

var (
	reEmail      = regexp.MustCompile(`(?i)\b[^@\s]+@[^@\s]+\.[^@\s]+\b`)
	reIPv4       = regexp.MustCompile(`\b(?:\d{1,3}\.){3}\d{1,3}\b`)
	reIPv6       = regexp.MustCompile(`(?i)(?:\b[0-9a-f]{1,4}:){2,7}[0-9a-f]{1,4}\b|::1\b`)
	reSSN        = regexp.MustCompile(`\b\d{3}-\d{2}-\d{4}\b`)
	reCard       = regexp.MustCompile(`\b(?:\d[ -]*?){13,19}\b`)
	reAWSKey     = regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`)
	reSecret     = regexp.MustCompile(`(?i)\b(sk|rk|ghp|xai)[-_][A-Za-z0-9]{16,}\b`)
	reJWT        = regexp.MustCompile(`\beyJ[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\b`)
	reBearerTok  = regexp.MustCompile(`(?i)Bearer\s+[A-Za-z0-9._-]{20,}`)
)

// Blocked returns true if body contains any of the patterns in the
// arch §19.1 PII list. The write path uses this to refuse to
// persist sensitive payloads.
func Blocked(body string) bool {
	return reEmail.MatchString(body) ||
		reIPv4.MatchString(body) ||
		reIPv6.MatchString(body) ||
		reSSN.MatchString(body) ||
		reCard.MatchString(body) ||
		reAWSKey.MatchString(body) ||
		reSecret.MatchString(body) ||
		reJWT.MatchString(body) ||
		reBearerTok.MatchString(body)
}
