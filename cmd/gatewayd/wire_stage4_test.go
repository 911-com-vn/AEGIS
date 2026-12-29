package main

import (
	"testing"

	"github.com/aegis/aegis/internal/budget"
	"github.com/aegis/aegis/internal/queue"
)

func TestSessionReleaseObserverReleasesOnTerminalEvents(t *testing.T) {
	sessions := queue.NewSessionSerializer()
	obs := wrapRunObserverWithSessions(nil, sessions)

	if !sessions.TryAcquire("sess_1", "run_1") {
		t.Fatal("expected run_1 to acquire sess_1")
	}
	// Non-terminal event must keep the session slot held.
	obs.Observe(budget.RunEvent{RunID: "run_1", Type: "running"})
	if sessions.TryAcquire("sess_1", "run_2") {
		t.Fatal("expected sess_1 to remain busy while run_1 is running")
	}
	// Terminal event frees the session slot so run_2 (e.g. quota retry or needs_input resume) proceeds.
	obs.Observe(budget.RunEvent{RunID: "run_1", Type: "failed"})
	if !sessions.TryAcquire("sess_1", "run_2") {
		t.Fatal("expected sess_1 to be released after terminal event for run_1")
	}
	obs.Observe(budget.RunEvent{RunID: "run_2", Type: "completed"})
	if got := sessions.ActiveRun("sess_1"); got != "" {
		t.Fatalf("expected sess_1 released after completion, got %q", got)
	}
}
