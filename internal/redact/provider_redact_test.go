package redact

import (
	"strings"
	"testing"
)

func TestScrubProviderSecrets(t *testing.T) {
	in := "Authorization: Bearer eyJhbGciOiJIUzI1NiJ9 key=sk-proj-1234567890abcdef pat=ghp_1234567890123456789012"
	out := ScrubProviderSecrets(in)
	if strings.Contains(out, "sk-proj-") || strings.Contains(out, "ghp_") || strings.Contains(out, "eyJhbGci") {
		t.Fatalf("secret leaked: %q", out)
	}
	m := ScrubSecretMap(map[string]string{"API_KEY": "secret", "NORMAL": "hello"})
	if m["API_KEY"] != "[REDACTED]" || m["NORMAL"] != "hello" {
		t.Fatalf("unexpected map scrub: %+v", m)
	}
}
