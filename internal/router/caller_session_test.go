package router

import (
	"regexp"
	"testing"
)

func TestCallerSessionIsBoundToTheCaller(t *testing.T) {
	if callerSession("ws_1", "usr_a", "") != "" {
		t.Fatal("no session became one")
	}
	safe := regexp.MustCompile(`^call_[0-9a-f]{32}$`)
	seen := map[string]bool{}
	for _, c := range [][3]string{
		{"ws_1", "usr_a", "s"}, {"ws_1", "usr_b", "s"}, {"ws_2", "usr_a", "s"},
		{"ws_1", "usr_a", "../../etc/passwd"}, {"ws_1", "usr_a", "sess_of_a_factory"},
	} {
		got := callerSession(c[0], c[1], c[2])
		if !safe.MatchString(got) || seen[got] {
			t.Errorf("%v -> %q", c, got)
		}
		seen[got] = true
		if got != callerSession(c[0], c[1], c[2]) {
			t.Errorf("%v does not keep its session", c)
		}
	}
}
