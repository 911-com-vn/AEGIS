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
		{"The orders table needs a composite index.", false},
	}
	for _, tc := range cases {
		if got := Blocked(tc.body); got != tc.blocked {
			t.Errorf("%q: blocked=%v want %v", tc.body, got, tc.blocked)
		}
	}
}
