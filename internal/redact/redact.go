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
	rePEM       = regexp.MustCompile(`(?s)-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----.*?-----END [A-Z0-9 ]*PRIVATE KEY-----`)
	reEmail     = regexp.MustCompile(`(?i)\b[^@\s]+@[^@\s]+\.[^@\s]+\b`)
	reIPv4      = regexp.MustCompile(`\b(?:\d{1,3}\.){3}\d{1,3}\b`)
	reIPv6      = regexp.MustCompile(`(?i)(?:\b[0-9a-f]{1,4}:){2,7}[0-9a-f]{1,4}\b|::1\b`)
	reSSN       = regexp.MustCompile(`\b\d{3}-\d{2}-\d{4}\b`)
	reCard      = regexp.MustCompile(`\b(?:\d[ -]*?){13,19}\b`)
	reAWSKey    = regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`)
	reAnthropic = regexp.MustCompile(`\bsk-ant-[A-Za-z0-9_-]{12,}\b`)
	reOpenAIPrj = regexp.MustCompile(`\bsk-proj-[A-Za-z0-9_-]{12,}\b`)
	reGHPat     = regexp.MustCompile(`\bgithub_pat_[A-Za-z0-9_]{20,}\b`)
	reGHApp     = regexp.MustCompile(`\bgh[so]_[A-Za-z0-9]{20,}\b`)
	reSlackBot  = regexp.MustCompile(`\bxoxb-[A-Za-z0-9-]{16,}\b`)
	reSlackApp  = regexp.MustCompile(`\bxapp-[A-Za-z0-9-]{16,}\b`)
	reLinear    = regexp.MustCompile(`\blin_api_[A-Za-z0-9]{20,}\b`)
	reGoogleAPI = regexp.MustCompile(`\bAIza[0-9A-Za-z_-]{20,}\b`)
	reSecret    = regexp.MustCompile(`(?i)\b(sk|rk|ghp|xai)[-_][A-Za-z0-9]{16,}\b`)
	reJWT       = regexp.MustCompile(`\beyJ[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\b`)
	reBearerTok = regexp.MustCompile(`(?i)Bearer\s+[A-Za-z0-9._-]{20,}`)

	// patterns is the ordered list Redact applies. Order matters only for
	// determinism of the replacement count; each pattern is independent.
	patterns = []*regexp.Regexp{
		rePEM,
		reEmail, reIPv4, reIPv6, reSSN, reCard,
		reAWSKey, reAnthropic, reOpenAIPrj, reGHPat, reGHApp,
		reSlackBot, reSlackApp, reLinear, reGoogleAPI,
		reSecret, reJWT, reBearerTok,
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
