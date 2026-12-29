package sanitize

import (
	"strings"
	"testing"
)

func TestSanitizePTY(t *testing.T) {
	raw := "hello \x1b]0;evil-title\x07\x1b[31mworld\x1b[0m\n"
	got := SanitizePTY(raw)
	if strings.Contains(got, "\x1b") || strings.Contains(got, "evil-title") {
		t.Fatalf("escape sequence leaked: %q", got)
	}
	if got != "hello world\n" {
		t.Fatalf("unexpected sanitized output: %q", got)
	}
}
