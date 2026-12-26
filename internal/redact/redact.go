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
	// §19.1 connection strings. Database and queue URLs are matched loosely,
	// since a password may hold ':' or '/'; other schemes need user:pass@.
	reDSN     = regexp.MustCompile(`(?i)\b(?:postgres(?:ql)?|mysql|mariadb|mongodb(?:\+srv)?|rediss?|amqps?|nats|sqlserver)://[^\s@"'<>]*:[^\s"'<>]+@[^\s"'<>]*`)
	reURLCred = regexp.MustCompile(`(?i)\b[a-z][a-z0-9+.-]*://[^\s:/@"'<>]*:[^\s/@"'<>]+@[^\s"'<>]*`)
	// Environment assignments. Upper case only, and no value that is itself a
	// reference ($VAR, <placeholder>), so code and templates pass.
	reEnvSecret = regexp.MustCompile(`\b[A-Z0-9_]*(?:API_?KEY|TOKEN|SECRET(?:_[A-Z0-9_]+)?|PASSWORD|PASSWD)\s*=\s*["']?[^\s"'$<{(*]{4,}["']?`)
	reHeader    = regexp.MustCompile(`(?i)\b(?:x-api-key:[ \t]*[^\s$<{*]{6,}|authorization:[ \t]*(?:basic|bearer|token|digest)[ \t]+[^\s$<{*]{6,}|(?:set-)?cookie:[ \t]*[^\s=;]+=[^\r\n]+)`)

	// §19.1 Vietnamese PII. Digits alone identify a CCCD (12, leading 0) or a
	// mobile number; the 9-digit CMND, bank accounts and pay need their label,
	// or every invoice number would match.
	reVNCCCD   = regexp.MustCompile(`\b0\d{11}\b`)
	reVNPhone  = regexp.MustCompile(`(?:\+84[ .-]?|\b0)[35789](?:[ .-]?\d){8}\b`)
	reVNLabel  = regexp.MustCompile(`(?i)(?:CMND|CCCD|căn cước(?: công dân)?|chứng minh nhân dân|số tài khoản|STK)(?:\s+số)?\s*(?:là|[:=#])?\s*\d[\d .-]{4,}\d`)
	reVNSalary = regexp.MustCompile(`(?i)(?:lương|thu nhập|thực lĩnh|thực nhận)[^\r\n]{0,40}?(?:\d[\d.,]{4,}|\d[\d.,]*\s*(?:triệu|tr|nghìn|k|vnđ|vnd|đồng|đ|₫))`)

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
		// Before the general patterns, which would cut these in half.
		reDSN, reURLCred, reHeader, reEnvSecret,
		reVNCCCD, reVNPhone, reVNLabel, reVNSalary,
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
