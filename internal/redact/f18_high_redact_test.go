package redact

import (
	"strings"
	"testing"
)

func TestF18HighRedactNewProviderPatterns(t *testing.T) {
	cases := []struct {
		name   string
		secret string
	}{
		{"anthropic", "sk-ant-api03-abcdefghijklmnop123456"},
		{"openai_proj", "sk-proj-abcdefghijklmnop123456"},
		{"github_pat", "github_pat_11ABCDEFG0123456789_abcdefghij"},
		{"github_ghs", "ghs_0123456789abcdefghij1234"},
		{"github_gho", "gho_0123456789abcdefghij1234"},
		{"slack_bot", "xoxb-1234567890-1234567890-abcdefghij"},
		{"slack_app", "xapp-1-A1234567890-1234567890-abcdef"},
		{"linear", "lin_api_0123456789abcdefghij1234"},
		{"google_aiza", "AIzaSyD-0123456789abcdefghij"},
		{"pem", "-----BEGIN RSA PRIVATE KEY-----\nMIIEpAIBAAKCAQEAtest\n-----END RSA PRIVATE KEY-----"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			in := "leak=" + tc.secret + " end"
			if !Blocked(in) {
				t.Fatalf("Blocked(%s) = false, want true", tc.name)
			}
			out, n := Redact(in)
			if n < 1 {
				t.Fatalf("Redact(%s) count = %d, want >= 1", tc.name, n)
			}
			if strings.Contains(out, tc.secret) {
				t.Fatalf("Redact(%s) leaked secret in %q", tc.name, out)
			}
		})
	}
}
