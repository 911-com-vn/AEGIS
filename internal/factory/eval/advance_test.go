package eval

import (
	"context"
	"testing"
	"time"
)

// A trial dispatched as a work item has no run ID until it ends; cancelling the
// benchmark must still reach it.
func TestCancelRunStopsATrialThatOnlyHasAWorkItem(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryStore()
	run := BenchmarkRun{ID: "brun_1", Status: RunRunning, TrialsTotal: 1, CreatedAt: time.Now()}
	if _, _, _, err := store.CreateBenchmarkRun(ctx, run, []BenchmarkTrial{
		{ID: "trial_1", BenchmarkRunID: run.ID, Status: TrialRunning, WorkItemID: "wi_1"},
	}); err != nil {
		t.Fatal(err)
	}
	var stopped []string
	svc := NewService(Config{Store: store})
	svc.SetCancelHook(func(_ context.Context, id string) error {
		stopped = append(stopped, id)
		return nil
	})
	if _, err := svc.CancelRun(ctx, run.ID); err != nil {
		t.Fatal(err)
	}
	if len(stopped) != 1 || stopped[0] != "wi_1" {
		t.Fatalf("stopped = %v", stopped)
	}
}
