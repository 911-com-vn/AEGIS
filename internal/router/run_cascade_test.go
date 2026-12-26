package router

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/cluster"
)

// seedRunTree records
//
//	root ── a (finished) ── a1
//	     └─ b (orphaned)
//	other, in the same task
func seedRunTree(runs cluster.RunStore) {
	for _, r := range []cluster.RunRecord{
		{RunID: "run_root", Status: cluster.RunRunning},
		{RunID: "run_a", ParentRunID: "run_root", Status: cluster.RunCompleted},
		{RunID: "run_a1", ParentRunID: "run_a", Status: cluster.RunQueued},
		{RunID: "run_b", ParentRunID: "run_root", Status: cluster.RunOrphaned},
		{RunID: "run_other", Status: cluster.RunRunning},
	} {
		r.TaskID, r.WorkspaceID, r.StartedBy = "tsk_1", "ws_1", "agt_a"
		runs.SetRecord(r)
	}
}

func wantStatus(t *testing.T, runs cluster.RunStore, want map[string]string) {
	t.Helper()
	for id, st := range want {
		if got, _ := runs.Get(id); got != st {
			t.Errorf("%s = %s, want %s", id, got, st)
		}
	}
}

var treeStopped = map[string]string{
	"run_a": cluster.RunCompleted, "run_a1": cluster.RunCancelled,
	"run_b": cluster.RunCancelled, "run_other": cluster.RunRunning,
}

func TestCancelStopsTheRunsBelow(t *testing.T) {
	r := newMCPRig(t)
	seedRunTree(r.runs)
	nc := &mcpCancelClient{}
	withCancelClient(t, nc)

	code, out := r.call(t, mcpHuman, "aegis_cancel", `{"run_id":"run_root"}`)
	if kids, _ := out["children_cancelled"].([]any); code != 200 || len(kids) != 2 {
		t.Fatalf("cancel = %d %v", code, out)
	}
	wantStatus(t, r.runs, treeStopped)
	wantStatus(t, r.runs, map[string]string{"run_root": cluster.RunCancelled})
	if len(nc.sent) != 3 {
		t.Fatalf("sent = %v", nc.sent)
	}
	// Nothing is left to stop.
	if _, out := r.call(t, mcpHuman, "aegis_cancel", `{"run_id":"run_root"}`); out["cancelled"] != false || len(nc.sent) != 3 {
		t.Fatalf("again = %v, sent %v", out, nc.sent)
	}
}

// Cancelling a run that ended by itself is a no-op, as before.
func TestCancelOfAFinishedRunLeavesItsChildren(t *testing.T) {
	r := newMCPRig(t)
	seedRunTree(r.runs)
	withCancelClient(t, &mcpCancelClient{})
	if code, out := r.call(t, mcpHuman, "aegis_cancel", `{"run_id":"run_a"}`); code != 200 || out["already_terminal"] != true {
		t.Fatalf("cancel = %d %v", code, out)
	}
	wantStatus(t, r.runs, map[string]string{"run_a": cluster.RunCompleted, "run_a1": cluster.RunQueued})
}

type failFor struct {
	runID string
	fail  bool
}

func (f *failFor) Publish(_ string, data []byte) error {
	if f.fail && string(data) == f.runID {
		return errors.New("nats: connection closed")
	}
	return nil
}

func TestUndeliveredChildCancelIsReportedAndRetried(t *testing.T) {
	r := newMCPRig(t)
	seedRunTree(r.runs)
	nc := &failFor{runID: "run_b", fail: true}
	withCancelClient(t, nc)
	svc := &RunService{Runs: r.runs, Ledger: r.ledger}
	p := auth.Principal{ID: "usr_h", Kind: auth.KindHuman, Workspaces: []string{"ws_1"}}

	code, out := svc.Cancel(context.Background(), p, "run_root")
	if code != 503 || out["error"] != "child_cancel_not_delivered" || out["cancelled"] != true {
		t.Fatalf("cancel = %d %v", code, out)
	}
	wantStatus(t, r.runs, map[string]string{"run_a1": cluster.RunCancelled, "run_b": cluster.RunOrphaned})

	nc.fail = false
	code, out = svc.Cancel(context.Background(), p, "run_root")
	if kids, _ := out["children_cancelled"].([]string); code != 200 || !slices.Equal(kids, []string{"run_b"}) {
		t.Fatalf("retry = %d %v", code, out)
	}
	wantStatus(t, r.runs, treeStopped)
}

// Denied approvals, timeouts and work items cancel through EmitRunCancel.
func TestEmitRunCancelStopsTheRunsBelow(t *testing.T) {
	r := newMCPRig(t)
	seedRunTree(r.runs)
	withCancelClient(t, &mcpCancelClient{})
	prev := cancelCascade
	t.Cleanup(func() { cancelCascade = prev })
	WireRunCancelCascade(r.runs, r.ledger)
	if err := EmitRunCancel(context.Background(), "ws_1", "run_root"); err != nil {
		t.Fatal(err)
	}
	wantStatus(t, r.runs, treeStopped)
}

// racingStore cancels the root the moment a run below it is recorded.
type racingStore struct {
	cluster.RunStore
	cancel func()
}

func (s *racingStore) SetRecord(rec cluster.RunRecord) {
	s.RunStore.SetRecord(rec)
	if rec.Status == cluster.RunQueued && rec.ParentRunID != "" {
		s.cancel()
	}
}

func TestNoRunStartsBelowACancelledOne(t *testing.T) {
	r := newMCPRig(t)
	seedRunTree(r.runs)
	svc := &RunService{Queue: r.queue, Ledger: r.ledger}
	// run_a itself is not cancelled: the run above it is.
	svc.Runs = &racingStore{RunStore: r.runs, cancel: func() { r.runs.Set("run_root", cluster.RunCancelled) }}
	p := auth.Principal{ID: "agt_a", Kind: auth.KindAgent, Workspaces: []string{"ws_1"}}
	code, out := svc.Dispatch(context.Background(), p, RunRequest{WorkspaceID: "ws_1", Prompt: "hi", IdempotencyKey: "k", TaskID: "tsk_1", parentRunID: "run_a"})
	if code != 409 || out["reason"] != "parent_cancelled" {
		t.Fatalf("dispatch = %d %v", code, out)
	}
	recs, _ := r.runs.ListByTask("tsk_1")
	for _, rec := range recs {
		if !strings.Contains("run_root run_a run_a1 run_b run_other", rec.RunID) && rec.Status != cluster.RunCancelled {
			t.Errorf("refused run left as %s", rec.Status)
		}
	}
}
