package cluster

import (
	"context"
	"testing"
	"time"
)

// Two stores on one database are two gateways: each has its own cache.
func TestPostgresTwoGatewaysAgreeOnTheStatusOfARun(t *testing.T) {
	a, dsn := newTestPgStore(t)
	cleanupRuns(t, dsn, "tsk_two_gw")
	defer cleanupRuns(t, dsn, "tsk_two_gw")
	b, err := NewPostgresRunStore(context.Background(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()

	for _, end := range []string{RunCompleted, RunFailed, RunCancelled} {
		id := "run_two_gw_" + end
		a.SetRecord(RunRecord{RunID: id, TaskID: "tsk_two_gw", WorkspaceID: "ws", Status: RunQueued})
		b.Set(id, RunRunning)
		a.Set(id, RunQueued)
		if st, _ := a.Get(id); st != RunRunning {
			t.Fatalf("a run that started went back to %s", st)
		}
		a.Set(id, end)
		for _, late := range []string{RunQueued, RunRunning, RunOrphaned, RunFailed, RunCompleted} {
			b.Set(id, late)
			if st, _ := b.Get(id); st != end {
				t.Fatalf("a late %s turned %s into %s", late, end, st)
			}
		}
	}

	// The gateway that dispatches a run need not be the one that made it.
	a.SetRecord(RunRecord{RunID: "run_two_gw_node", TaskID: "tsk_two_gw", WorkspaceID: "ws", Status: RunQueued})
	b.SetRecord(RunRecord{RunID: "run_two_gw_node", NodeID: "node_1"})
	a.Set("run_two_gw_node", RunRunning)
	if rec, _ := a.Record("run_two_gw_node"); rec.NodeID != "node_1" || rec.Status != RunRunning {
		t.Fatalf("the node is lost: %+v", rec)
	}
	// B marks it orphaned; A, whose cache says RUNNING, hears from it again.
	b.Set("run_two_gw_node", RunOrphaned)
	a.mu.Lock()
	seen := a.last["run_two_gw_node"]
	seen.status, seen.writtenAt = RunRunning, time.Now().Add(-time.Minute)
	a.last["run_two_gw_node"] = seen
	a.mu.Unlock()
	a.Set("run_two_gw_node", RunRunning)
	if st, _ := b.Get("run_two_gw_node"); st != RunRunning {
		t.Fatalf("a run that reports again is %s", st)
	}
}
