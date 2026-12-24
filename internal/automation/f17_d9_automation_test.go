package automation

import (
	"testing"
	"time"
)

func TestOnceWaitConnectorsWorkflowWaitAndCalendar(t *testing.T) {
	now := time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)
	if got := EvaluateOnceWait(OnceWaitRecord{DueAt: now, Attempts: 0, MaxAttempts: 3}, now); got != "run" {
		t.Fatalf("got %q", got)
	}
	if !IsSupportedConnectorKind("linear") || IsSupportedConnectorKind("unknown_app") {
		t.Fatal("connector registry mismatch")
	}
	if got := EvaluateWorkflowWait(WorkflowWaitRecipe{StartedAt: now.Add(-2 * time.Minute), Timeout: time.Minute}, now); got != "timeout" {
		t.Fatalf("expected timeout, got %q", got)
	}
	runs, err := PreviewNextRuns("0 * * * *", "auto_1", now, 3, time.Minute)
	if err != nil || len(runs) != 3 {
		t.Fatalf("preview failed: %+v err=%v", runs, err)
	}
}
