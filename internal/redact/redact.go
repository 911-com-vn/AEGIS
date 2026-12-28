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

import (
	"regexp"
	"strings"
)

type patternRule struct {
	re  *regexp.Regexp
	may func(s string, f stringFeatures) bool
}

type stringFeatures struct {
	digits, maxDigitRun, maxDigitSepSpan, digitDotDigit, dots, colons, hexColons int
	hasAt, hasDash, hasUnder, hasEq, hasNonASCII, hasZero                        bool
}

func scanFeatures(s string) stringFeatures {
	var f stringFeatures
	var curRun, curSepDigits int
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= '0' && c <= '9' {
			f.digits++
			f.hasZero = f.hasZero || c == '0'
			curRun++
			curSepDigits++
			if curRun > f.maxDigitRun {
				f.maxDigitRun = curRun
			}
			if curSepDigits > f.maxDigitSepSpan {
				f.maxDigitSepSpan = curSepDigits
			}
			continue
		}
		curRun = 0
		if c != ' ' && c != '-' && c != '.' {
			curSepDigits = 0
		}
		switch c {
		case '.':
			f.dots++
			if i > 0 && i+1 < len(s) && s[i-1] >= '0' && s[i-1] <= '9' && s[i+1] >= '0' && s[i+1] <= '9' {
				f.digitDotDigit++
			}
		case ':':
			f.colons++
			if i > 0 && ((s[i-1] >= '0' && s[i-1] <= '9') || (s[i-1] >= 'a' && s[i-1] <= 'f') || (s[i-1] >= 'A' && s[i-1] <= 'F')) {
				f.hexColons++
			}
		case '@':
			f.hasAt = true
		case '-':
			f.hasDash = true
		case '_':
			f.hasUnder = true
		case '=':
			f.hasEq = true
		default:
			if c >= 0x80 {
				f.hasNonASCII = true
			}
		}
	}
	return f
}

// containsFoldASCII reports whether s contains the lowercase ASCII needle
// without allocating.
func containsFoldASCII(s, needle string) bool {
	n := len(needle)
	if n == 0 || len(s) < n {
		return n == 0
	}
	lo, hi := needle[0], needle[0]
	if lo >= 'a' && lo <= 'z' {
		hi = lo - ('a' - 'A')
	}
	for i, limit := 0, len(s)-n; i <= limit; i++ {
		if s[i] != lo && s[i] != hi {
			continue
		}
		j := 1
		for ; j < n; j++ {
			b := s[i+j]
			if b >= 'A' && b <= 'Z' {
				b += 'a' - 'A'
			}
			if b != needle[j] {
				break
			}
		}
		if j == n {
			return true
		}
	}
	return false
}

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

	// rules pairs each ordered pattern with a strictly necessary pre-filter so
	// clean payloads skip RE2 execution while producing identical output and
	// replacement counts to an unguarded sequential scan.
	rules = []patternRule{
		{rePEM, func(s string, _ stringFeatures) bool { return strings.Contains(s, "-----BEGIN ") }},
		// Before the general patterns, which would cut these in half.
		{reDSN, func(s string, f stringFeatures) bool { return f.hasAt && f.colons >= 2 && strings.Contains(s, "://") }},
		{reURLCred, func(s string, f stringFeatures) bool { return f.hasAt && f.colons >= 2 && strings.Contains(s, "://") }},
		{reHeader, func(s string, f stringFeatures) bool {
			return f.colons > 0 && (containsFoldASCII(s, "x-api-key:") || containsFoldASCII(s, "authorization:") || containsFoldASCII(s, "cookie:"))
		}},
		{reEnvSecret, func(s string, f stringFeatures) bool {
			return f.hasEq && (strings.Contains(s, "KEY") || strings.Contains(s, "TOKEN") || strings.Contains(s, "SECRET") || strings.Contains(s, "PASSW"))
		}},
		{reVNCCCD, func(_ string, f stringFeatures) bool { return f.hasZero && f.maxDigitRun >= 12 }},
		{reVNPhone, func(_ string, f stringFeatures) bool { return f.maxDigitSepSpan >= 10 }},
		{reVNLabel, func(s string, f stringFeatures) bool {
			return f.digits >= 2 && (f.hasNonASCII || containsFoldASCII(s, "cmnd") || containsFoldASCII(s, "cccd") || containsFoldASCII(s, "stk"))
		}},
		{reVNSalary, func(_ string, f stringFeatures) bool { return f.digits >= 1 && f.hasNonASCII }},
		{reEmail, func(_ string, f stringFeatures) bool { return f.hasAt && f.dots >= 1 }},
		{reIPv4, func(_ string, f stringFeatures) bool { return f.digits >= 4 && f.digitDotDigit >= 3 }},
		{reIPv6, func(s string, f stringFeatures) bool {
			return f.colons >= 2 && (f.hexColons >= 2 || strings.Contains(s, "::1"))
		}},
		{reSSN, func(_ string, f stringFeatures) bool { return f.maxDigitSepSpan >= 9 && f.hasDash }},
		{reCard, func(_ string, f stringFeatures) bool { return f.maxDigitSepSpan >= 13 }},
		{reAWSKey, func(s string, _ stringFeatures) bool { return strings.Contains(s, "AKIA") }},
		{reAnthropic, func(s string, f stringFeatures) bool { return f.hasDash && strings.Contains(s, "sk-ant-") }},
		{reOpenAIPrj, func(s string, f stringFeatures) bool { return f.hasDash && strings.Contains(s, "sk-proj-") }},
		{reGHPat, func(s string, f stringFeatures) bool { return f.hasUnder && strings.Contains(s, "github_pat_") }},
		{reGHApp, func(s string, f stringFeatures) bool {
			return f.hasUnder && (strings.Contains(s, "ghs_") || strings.Contains(s, "gho_"))
		}},
		{reSlackBot, func(s string, f stringFeatures) bool { return f.hasDash && strings.Contains(s, "xoxb-") }},
		{reSlackApp, func(s string, f stringFeatures) bool { return f.hasDash && strings.Contains(s, "xapp-") }},
		{reLinear, func(s string, f stringFeatures) bool { return f.hasUnder && strings.Contains(s, "lin_api_") }},
		{reGoogleAPI, func(s string, _ stringFeatures) bool { return strings.Contains(s, "AIza") }},
		{reSecret, func(s string, f stringFeatures) bool {
			if len(s) < 19 || (!f.hasDash && !f.hasUnder) {
				return false
			}
			return containsFoldASCII(s, "sk-") || containsFoldASCII(s, "sk_") ||
				containsFoldASCII(s, "rk-") || containsFoldASCII(s, "rk_") ||
				containsFoldASCII(s, "ghp-") || containsFoldASCII(s, "ghp_") ||
				containsFoldASCII(s, "xai-") || containsFoldASCII(s, "xai_")
		}},
		{reJWT, func(s string, f stringFeatures) bool { return f.dots >= 2 && strings.Contains(s, "eyJ") }},
		{reBearerTok, func(s string, _ stringFeatures) bool { return len(s) >= 27 && containsFoldASCII(s, "bearer") }},
	}

	// patterns is kept for tests/callers inspecting the ordered list.
	patterns = func() []*regexp.Regexp {
		out := make([]*regexp.Regexp, len(rules))
		for i, r := range rules {
			out[i] = r.re
		}
		return out
	}()
)

// Blocked reports whether body contains any of the arch §19.1 PII
// patterns. Kept for back-compat with the knowledge write path.
func Blocked(body string) bool {
	if body == "" {
		return false
	}
	f := scanFeatures(body)
	for _, r := range rules {
		if r.may(body, f) && r.re.MatchString(body) {
			return true
		}
	}
	return false
}

// Redact replaces every PII match in body with "***" and returns the
// redacted string plus the number of replacements made. A body with no
// matches is returned unchanged with count 0.
func Redact(body string) (string, int) {
	if body == "" {
		return "", 0
	}
	out := body
	f := scanFeatures(out)
	n := 0
	for _, r := range rules {
		if !r.may(out, f) {
			continue
		}
		prev := n
		out = r.re.ReplaceAllStringFunc(out, func(string) string {
			n++
			return "***"
		})
		if n != prev {
			f = scanFeatures(out)
		}
	}
	return out, n
}
