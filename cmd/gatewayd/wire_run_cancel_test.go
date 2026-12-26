package main

import (
	"testing"
	"time"
)

func TestCancelRetryWaitsBeforeSendingAgain(t *testing.T) {
	r := cancelRetry{due: map[string]time.Time{}}
	t0 := time.Now()
	for _, step := range []struct {
		after time.Duration
		want  bool
	}{
		{0, false}, {5 * time.Second, false}, // still stopping
		{16 * time.Second, true}, {20 * time.Second, false}, {47 * time.Second, true},
		{3 * time.Hour, false}, // forgotten: the grace starts anew
	} {
		if got := r.take("run_1", t0.Add(step.after)); got != step.want {
			t.Errorf("after %s = %v", step.after, got)
		}
	}
	r.take("run_2", t0.Add(9*time.Hour))
	if len(r.due) != 1 {
		t.Errorf("silent runs kept: %v", r.due)
	}
}
