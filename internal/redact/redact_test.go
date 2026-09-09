package redact

import (
	"strings"
	"testing"
)

func TestRedactPatterns(t *testing.T) {
	cases := []struct {
		name  string
		in    string
		wantN int
	}{
		{"email", "contact user@example.com now", 1},
		{"ipv4", "host 192.168.1.1 is up", 1},
		{"ipv6", "addr 2001:db8::1 here", 1},
		{"ssn", "ssn 123-45-6789", 1},
		{"card", "card 4111 1111 1111 1111", 1},
		{"aws", "key AKIAIOSFODNN7EXAMPLE", 1},
		{"secret", "sk-abcdefghijklmnopqrstuvwxyz123456", 1},
		{"jwt", "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.dozjgNryP4J3jVmNHl0w5N_XgL0n3I9PlFUP0THsR8U", 1},
		{"bearer", "Authorization: Bearer abcdefghijklmnopqrstuvwxyz123456", 1},
		{"none", "plain text with no secrets", 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, n := Redact(tc.in)
			if n != tc.wantN {
				t.Fatalf("Redact(%q) count = %d, want %d", tc.in, n, tc.wantN)
			}
			if tc.wantN > 0 && strings.Contains(out, "user@example.com") && tc.name == "email" {
				t.Fatalf("Redact(%q) = %q, want PII removed", tc.in, out)
			}
			if tc.wantN == 0 && out != tc.in {
				t.Fatalf("Redact(%q) = %q, want unchanged", tc.in, out)
			}
		})
	}
}

func TestRedactDeterministic(t *testing.T) {
	// 1000 runs must produce identical output (no map iteration order).
	in := "email user@example.com and token sk-abcdefghijklmnopqrstuvwxyz123456"
	first, _ := Redact(in)
	for i := 0; i < 1000; i++ {
		out, _ := Redact(in)
		if out != first {
			t.Fatalf("run %d: Redact not deterministic: %q != %q", i, out, first)
		}
	}
}

func TestBlocked(t *testing.T) {
	if !Blocked("email user@example.com") {
		t.Fatal("Blocked should be true for email")
	}
	if Blocked("plain text") {
		t.Fatal("Blocked should be false for plain text")
	}
}
