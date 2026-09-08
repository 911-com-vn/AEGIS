// tests/integration/redaction_pii_test.go — F10 Task 4
// Full PII list per arch §19.1: write-path redaction must
// detect every pattern. The existing internal/knowledge/redactor.go
// exposes Blocked(body) bool — the gate the write path uses to
// refuse to persist sensitive payloads.
package integration

import (
	"strings"
	"testing"

	"github.com/aegis/aegis/internal/knowledge"
)

func TestRedactorCoversArch191List(t *testing.T) {
	cases := []struct {
		name      string
		input     string
		hasPII    string // a substring that MUST trigger Blocked
	}{
		{"email", "Contact alice@example.com for details", "alice@example.com"},
		{"ipv4", "Server is at 10.0.0.42 behind the proxy", "10.0.0.42"},
		{"ipv6", "Client ::1 connected successfully", "::1"},
		{"ssn", "SSN 123-45-6789 on file", "123-45-6789"},
		{"aws_access_key", "Key AKIAIOSFODNN7EXAMPLE leaked", "AKIAIOSFODNN7EXAMPLE"},
		{"github_token", "Token ghp_1234567890abcdefghijklmnopqrstuvwxyz here", "ghp_1234567890abcdefghijklmnopqrstuvwxyz"},
		{"openai_secret", "Bearer sk-1234567890abcdefghijklmn is leaked", "sk-1234567890abcdefghijklmn"},
		{"long_card_like", "Charge 4111 1111 1111 1111 today", "4111 1111 1111 1111"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if !knowledge.Blocked(tc.input) {
				t.Errorf("Blocked(%q) returned false; expected true (PII present: %q)", tc.input, tc.hasPII)
			}
			if !strings.Contains(tc.input, tc.hasPII) {
				t.Errorf("test bug: input missing expected PII substring %q", tc.hasPII)
			}
		})
	}
}

func TestRedactorCleanTextPasses(t *testing.T) {
	clean := []string{
		"deploy the latest build to staging",
		"rebuild index, no other changes",
		"hi from the team",
	}
	for _, s := range clean {
		if knowledge.Blocked(s) {
			t.Errorf("clean text flagged: %q", s)
		}
	}
}
