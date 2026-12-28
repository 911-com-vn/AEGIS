package integration

import (
	"errors"
	"os"
	"regexp"
	"strings"

	"github.com/aegis/aegis/internal/redact"
)

// ErrDLPRedactionFailed indicates fail-closed outbound DLP rejection (F19-F3).
var ErrDLPRedactionFailed = errors.New("dlp_redaction_failed")

var extendedSecretPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?s)-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----.*?-----END [A-Z0-9 ]*PRIVATE KEY-----`),
	regexp.MustCompile(`-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----[^\r\n]*`),
	regexp.MustCompile(`\bsk-ant-[A-Za-z0-9_-]{10,}\b`),
	regexp.MustCompile(`\bsk-(?:proj|svcacct|admin|none)-[A-Za-z0-9_-]{10,}\b`),
	regexp.MustCompile(`(?i)\bsk-[A-Za-z0-9_-]{20,}\b`),
	regexp.MustCompile(`\b(?:github_pat|ghp|gho|ghu|ghs|ghr)_[A-Za-z0-9_]{16,}\b`),
	regexp.MustCompile(`\bxox[baprs]-[A-Za-z0-9-]{10,}\b`),
	regexp.MustCompile(`\bxapp-[A-Za-z0-9-]{10,}\b`),
	regexp.MustCompile(`\blin_api_[A-Za-z0-9]{16,}\b`),
	regexp.MustCompile(`\bAIza[0-9A-Za-z_-]{35}\b`),
	regexp.MustCompile(`\b(?:AKIA|ASIA)[0-9A-Z]{16}\b`),
	regexp.MustCompile(`https?://[^/\s:@]+:[^/\s@]+@`),
}

var knownSecretEnvKeys = []string{
	"AEGIS_GITHUB_TOKEN",
	"AEGIS_LINEAR_API_KEY",
	"AEGIS_SLACK_BOT_TOKEN",
	"AEGIS_GITHUB_WEBHOOK_SECRET",
	"AEGIS_LINEAR_WEBHOOK_SECRET",
	"AEGIS_SLACK_SIGNING_SECRET",
}

// ScrubOutbound applies internal/redact plus extended provider secret patterns
// and exact-known-secret scrubbing. Fails closed if an injected redactor fails
// or a known secret survives scrubbing.
func ScrubOutbound(body string, extraSecrets ...string) (string, int, error) {
	return scrubWithRedactor(body, nil, extraSecrets...)
}

func scrubWithRedactor(body string, custom func(string) (string, error), extraSecrets ...string) (string, int, error) {
	out := body
	total := 0
	if custom != nil {
		var err error
		out, err = custom(out)
		if err != nil {
			return "", 0, fmtDLPError(err)
		}
	}

	secrets := collectKnownSecrets(extraSecrets...)
	for _, sec := range secrets {
		if strings.Contains(out, sec) {
			total += strings.Count(out, sec)
			out = strings.ReplaceAll(out, sec, "***")
		}
	}

	redacted, n := redact.Redact(out)
	out = redacted
	total += n

	for _, re := range extendedSecretPatterns {
		out = re.ReplaceAllStringFunc(out, func(string) string {
			total++
			return "***"
		})
	}

	if hasResidualSecret(out, secrets...) {
		return "", 0, ErrDLPRedactionFailed
	}
	return out, total, nil
}

func collectKnownSecrets(extra ...string) []string {
	seen := map[string]bool{}
	var out []string
	add := func(s string) {
		if len(s) >= 6 && !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	for _, s := range extra {
		add(s)
	}
	for _, k := range knownSecretEnvKeys {
		if v := os.Getenv(k); v != "" {
			add(v)
		}
	}
	return out
}

func hasResidualSecret(s string, secrets ...string) bool {
	if strings.Contains(s, "PRIVATE KEY-----") {
		return true
	}
	for _, sec := range secrets {
		if len(sec) >= 6 && strings.Contains(s, sec) {
			return true
		}
	}
	for _, re := range extendedSecretPatterns {
		if re.MatchString(s) {
			return true
		}
	}
	return false
}

func fmtDLPError(err error) error {
	if errors.Is(err, ErrDLPRedactionFailed) {
		return err
	}
	return errors.Join(ErrDLPRedactionFailed, err)
}

// SecretsIn returns the credentials found in s: provider keys, private keys,
// logins in URLs, and the gateway's own secrets. Unlike ScrubOutbound it leaves
// out personal data, which source code may well contain.
func SecretsIn(s string) []string {
	var out []string
	for _, sec := range collectKnownSecrets() {
		if strings.Contains(s, sec) {
			out = append(out, sec)
		}
	}
	for _, re := range extendedSecretPatterns {
		out = append(out, re.FindAllString(s, -1)...)
	}
	return out
}
