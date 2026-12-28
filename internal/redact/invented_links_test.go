package redact

import (
	"strings"
	"testing"
)

func TestScrubInventedHostLinks_AndIdentityRedaction(t *testing.T) {
	in := "See http://localhost:3000/preview and https://192.168.1.10/admin or https://github.com/911-com-vn/AEGIS"
	out, count := ScrubInventedHostLinks(in, []string{"docs.example.com"})
	if count != 2 {
		t.Fatalf("expected 2 redacted internal links, got %d (%s)", count, out)
	}
	if strings.Contains(out, "localhost:3000") || strings.Contains(out, "192.168.1.10") {
		t.Fatalf("internal links leaked: %s", out)
	}
	if !strings.Contains(out, "https://github.com/911-com-vn/AEGIS") {
		t.Fatalf("public link should be preserved: %s", out)
	}

	red := RedactPrincipalIdentity("author alice@corp.io used ghp_1234567890abcdef", []string{"alice@corp.io"}, []string{"ghp_1234567890abcdef"})
	if strings.Contains(red, "alice@corp.io") || strings.Contains(red, "ghp_1234567890abcdef") {
		t.Fatalf("identity leaked: %s", red)
	}
}
