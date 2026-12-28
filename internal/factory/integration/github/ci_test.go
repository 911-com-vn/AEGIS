package github

import (
	"strings"
	"testing"
)

func TestErrorLines(t *testing.T) {
	log := "2026-12-28T10:00:00.1Z \x1b[31mok\x1b[0m 1\r\n" + strings.Repeat("noise\n", 100) +
		"not ok 1 - known # TODO later\ncontext\nnoise\nnoise\nnoise\nnoise\n" +
		"before\n2026-12-28T10:00:00.1Z --- FAIL: TestX (0.0s)\nafter\n" + strings.Repeat("noise\n", 100)
	got := ErrorLines(log, 1000)
	if !strings.HasPrefix(got, "before\n--- FAIL: TestX (0.0s)\nafter\n") || strings.Contains(got, "known") {
		t.Errorf("got:\n%s", got)
	}
	if tail := ErrorLines(strings.Repeat("a\n", 100)+"last", 1000); !strings.HasSuffix(tail, "last\n") {
		t.Errorf("without a failure line the end counts, got:\n%s", tail)
	}
	if long := ErrorLines("error: "+strings.Repeat("é", 1000), 100); len(long) > 110 {
		t.Errorf("not cut: %d", len(long))
	}
}
