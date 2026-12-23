// integration test file for F16 (design section 12).
//
// The in-memory fakes are shared with the work item service test.
package integration

import (
	"context"
	"strings"
	"testing"
)

// TestWorkItemDispatchSinglePath proves F16-L1: every stage run carries a run
// id and every dispatch went through the queue enqueuer, never another path.
func TestWorkItemDispatchSinglePath(t *testing.T) {
	ctx := context.Background()
	h := wifNewHarness(t, wifBlueprintFiles())

	if err := h.svc.Advance(ctx, h.wi.ID); err != nil {
		t.Fatalf("advance: %v", err)
	}
	if err := h.svc.OnRunTerminal(ctx, h.store.runsFor(h.wi.ID)[0].RunID, "completed", "", nil, "", ""); err != nil {
		t.Fatalf("run terminal: %v", err)
	}
	runs := h.store.runsFor(h.wi.ID)
	if len(runs) != 2 {
		t.Fatalf("stage runs = %d, want 2", len(runs))
	}
	if err := h.svc.OnRunTerminal(ctx, runs[1].RunID, "completed", "", nil, "", ""); err != nil {
		t.Fatalf("run terminal 2: %v", err)
	}

	all := h.store.runsFor(h.wi.ID)
	if len(all) < 2 {
		t.Fatalf("stage runs = %d, want at least 2", len(all))
	}
	for _, sr := range all {
		if sr.RunID == "" {
			t.Errorf("stage run %s has no run_id (F16-L1)", sr.ID)
		}
		if !strings.HasPrefix(sr.RunID, "run_") {
			t.Errorf("stage run %s has the run id %q, want a run_ id", sr.ID, sr.RunID)
		}
		if sr.TaskID != h.wi.BudgetTaskID {
			t.Errorf("stage run %s has the task id %q, want the shared budget task %q", sr.ID, sr.TaskID, h.wi.BudgetTaskID)
		}
	}

	tasks := h.enqueuer.recorded()
	if len(tasks) != len(all) {
		t.Errorf("enqueued %d task(s) for %d stage run(s) (F16-L1: one dispatch path)", len(tasks), len(all))
	}
	for _, task := range tasks {
		if task.RunID == "" {
			t.Error("an enqueued task has no run id (F16-L1)")
		}
		if task.TaskID != h.wi.BudgetTaskID {
			t.Errorf("task id = %q, want the shared budget task %q", task.TaskID, h.wi.BudgetTaskID)
		}
		if task.WorkspaceID != h.wi.WorkspaceID {
			t.Errorf("task workspace = %q, want %q", task.WorkspaceID, h.wi.WorkspaceID)
		}
	}

	// A blocked dispatch must not reach the queue at all.
	h2 := wifNewHarness(t, wifBlueprintFiles())
	h2.budget.charge(h2.wi.BudgetTaskID, int(h2.wi.BudgetLimitTenths))
	if err := h2.svc.Advance(ctx, h2.wi.ID); err != nil {
		t.Fatalf("advance 2: %v", err)
	}
	if tasks := h2.enqueuer.recorded(); len(tasks) != 0 {
		t.Errorf("enqueued %d task(s) although the budget was exhausted", len(tasks))
	}
}
