package knowledge

import "testing"

func TestBlockedPII(t *testing.T) {
	cases := []struct {
		body    string
		blocked bool
	}{
		{"contact me at ada@example.com please", true},
		{"card 4111 1111 1111 1111 on file", true},
		{"token sk-abcdefghijklmnopqrst", true},
		{"github ghp_abcdefghijklmnopqrst", true},
		// F10 — full arch §19.1 list.
		{"server is at 10.0.0.42 behind the proxy", true},        // IPv4
		{"client ::1 connected successfully", true},              // IPv6
		{"SSN 123-45-6789 on file", true},                         // SSN
		{"Key AKIAIOSFODNN7EXAMPLE leaked", true},                 // AWS access key
		{"auth header eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxIn0.SflKxw", true}, // JWT
		{"Authorization: Bearer abc123def456ghi789jkl012mno", true}, // Bearer
		{"The orders table needs a composite index.", false},
	}
	for _, tc := range cases {
		if got := Blocked(tc.body); got != tc.blocked {
			t.Errorf("%q: blocked=%v want %v", tc.body, got, tc.blocked)
		}
	}
}
