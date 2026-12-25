package cluster

import (
	"testing"
	"time"
)

func TestRunStateStoreSetAndGet(t *testing.T) {
	s := NewRunStateStore()
	if _, ok := s.Get("run_x"); ok {
		t.Fatal("an unknown run must not be reported as known")
	}
	s.Set("run_x", RunRunning)
	if got, ok := s.Get("run_x"); !ok || got != RunRunning {
		t.Fatalf("Get = (%q, %v), want (%q, true)", got, ok, RunRunning)
	}
}

func TestRunStateStoreKeepsAttributionAcrossStatusOnlySets(t *testing.T) {
	// The NATS consumer records attribution on the events that carry it, and a
	// status-only update must not wipe it - otherwise a run would fall out of
	// its task tree the moment a stdout event arrived.
	s := NewRunStateStore()
	s.SetRecord(RunRecord{RunID: "run_a", TaskID: "tsk_a", WorkspaceID: "ws_a", Status: RunQueued})
	s.Set("run_a", RunRunning)

	rec, ok := s.Record("run_a")
	if !ok {
		t.Fatal("run_a vanished")
	}
	if rec.TaskID != "tsk_a" || rec.WorkspaceID != "ws_a" {
		t.Fatalf("attribution was lost: %+v", rec)
	}
	if rec.Status != RunRunning {
		t.Fatalf("status = %q, want %q", rec.Status, RunRunning)
	}
	if rec.UpdatedAt.IsZero() {
		t.Fatal("UpdatedAt was not set")
	}
}

func TestRunStateStoreListByTaskIsScopedAndOrdered(t *testing.T) {
	s := NewRunStateStore()
	// Inserted in chronological order, which is the order ListByTask owes the
	// caller: a tree rendered oldest-first is the one that reads as history.
	s.SetRecord(RunRecord{RunID: "run_1", TaskID: "tsk_t", WorkspaceID: "ws_t", Status: RunQueued})
	time.Sleep(2 * time.Millisecond)
	s.SetRecord(RunRecord{RunID: "run_2", TaskID: "tsk_t", WorkspaceID: "ws_t", Status: RunQueued})
	s.SetRecord(RunRecord{RunID: "run_other", TaskID: "tsk_other", WorkspaceID: "ws_t", Status: RunQueued})
	s.Set("run_untasked", RunQueued)

	got, err := s.ListByTask("tsk_t")
	if err != nil {
		t.Fatalf("ListByTask: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("ListByTask returned %d runs, want 2", len(got))
	}
	for _, r := range got {
		if r.TaskID != "tsk_t" {
			t.Fatalf("ListByTask leaked a run from another task: %+v", r)
		}
	}
	// Oldest first. On an equal UpdatedAt the tie-break is RunID, so the order
	// never depends on map iteration.
	if got[0].RunID != "run_1" || got[1].RunID != "run_2" {
		t.Fatalf("ordering is not stable: %s, %s", got[0].RunID, got[1].RunID)
	}
	nope, _ := s.ListByTask("tsk_nope")
	if len(nope) != 0 {
		t.Fatal("an unknown task must list nothing")
	}
	empty, _ := s.ListByTask("")
	if len(empty) != 0 {
		t.Fatal("an empty task id must list nothing rather than everything")
	}
}

func TestRunStateStoreRetaskingMovesTheRun(t *testing.T) {
	// A run must never appear under two tasks: the budget and the cancel-tree
	// both key on the task, so a stale index entry would let one task's cancel
	// reach another task's run.
	s := NewRunStateStore()
	s.SetRecord(RunRecord{RunID: "run_m", TaskID: "tsk_first", WorkspaceID: "ws", Status: RunQueued})
	s.SetRecord(RunRecord{RunID: "run_m", TaskID: "tsk_second", WorkspaceID: "ws", Status: RunQueued})

	first, _ := s.ListByTask("tsk_first")
	if n := len(first); n != 0 {
		t.Fatalf("the run is still indexed under its old task (%d entries)", n)
	}
	second, _ := s.ListByTask("tsk_second")
	if n := len(second); n != 1 {
		t.Fatalf("the run is not indexed under its new task (%d entries)", n)
	}
}

func TestRunStateStoreStatusOverwriteIsVisibleInListByTask(t *testing.T) {
	s := NewRunStateStore()
	s.SetRecord(RunRecord{RunID: "run_s", TaskID: "tsk_s", WorkspaceID: "ws", Status: RunQueued})
	time.Sleep(2 * time.Millisecond)
	s.SetRecord(RunRecord{RunID: "run_s", Status: RunCancelled})

	got, err := s.ListByTask("tsk_s")
	if err != nil {
		t.Fatalf("ListByTask: %v", err)
	}
	if len(got) != 1 || got[0].Status != RunCancelled {
		t.Fatalf("ListByTask did not reflect the new status: %+v", got)
	}
	if got[0].TaskID != "tsk_s" {
		t.Fatalf("status update dropped the task: %+v", got[0])
	}
}

func TestTerminal(t *testing.T) {
	for _, s := range []string{RunCompleted, RunFailed, RunCancelled, RunOrphaned} {
		if !Terminal(s) {
			t.Fatalf("%q must be terminal", s)
		}
	}
	for _, s := range []string{RunQueued, RunRunning, "", "SOMETHING_ELSE"} {
		if Terminal(s) {
			t.Fatalf("%q must not be terminal", s)
		}
	}
}

// A stopping agent still has events in flight; none of them may reopen the run.
func TestCancelledRunStaysCancelled(t *testing.T) {
	s := NewRunStateStore()
	s.SetRecord(RunRecord{RunID: "run_c", TaskID: "tsk_c", WorkspaceID: "ws", Status: RunRunning})
	s.Set("run_c", RunCancelled)
	for _, late := range []string{RunRunning, RunCompleted, RunFailed} {
		s.Set("run_c", late)
		if st, _ := s.Get("run_c"); st != RunCancelled {
			t.Fatalf("late %s reopened the run: %s", late, st)
		}
	}
}
