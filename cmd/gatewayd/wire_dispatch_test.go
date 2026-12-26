package main

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/budget"
	"github.com/aegis/aegis/internal/cluster"
	"github.com/aegis/aegis/internal/queue"
)

func TestUnplacedRunFails(t *testing.T) {
	runs := cluster.NewRunStateStore()
	for id, status := range map[string]string{"run_q": cluster.RunQueued, "run_c": cluster.RunCancelled} {
		runs.SetRecord(cluster.RunRecord{RunID: id, Status: status})
	}
	sent := map[string][]byte{}
	var natsErr error
	giveUp := failUnplaced(func(subject string, b []byte) error { sent[subject] = b; return natsErr }, runs)
	giveUp(context.Background(), queue.DispatchTask{WorkspaceID: "ws", RunID: "run_q"}, errors.New("no node"))
	giveUp(context.Background(), queue.DispatchTask{WorkspaceID: "ws", RunID: "run_c"}, errors.New("no node"))
	if len(sent) != 1 {
		t.Fatalf("sent %d events, want one, not for the cancelled run", len(sent))
	}
	var ev map[string]any
	if err := json.Unmarshal(sent["aegis.v1.ws.run.gateway.run_q.failed"], &ev); err != nil {
		t.Fatal(err)
	}
	if ev["type"] != "failed" || ev["run_id"] != "run_q" || ev["error"] != "no node" {
		t.Fatalf("event %v", ev)
	}
	natsErr = errors.New("nats is down")
	giveUp(context.Background(), queue.DispatchTask{WorkspaceID: "ws", RunID: "run_q"}, errors.New("no node"))
	if status, _ := runs.Get("run_q"); status != cluster.RunFailed {
		t.Fatalf("status %s without NATS", status)
	}
}

func TestWaitingRunsAreNotSwept(t *testing.T) {
	runs := cluster.NewRunStateStore()
	runs.SetRecord(cluster.RunRecord{RunID: "run_waits", Status: cluster.RunQueued})
	runs.SetRecord(cluster.RunRecord{RunID: "run_sent", Status: cluster.RunQueued, NodeID: "node_a"})
	rec, _ := runs.Record("run_waits")
	if got := waitingRuns(runs, rec.CreatedAt.Add(40*time.Minute)); len(got) != 1 || !got["run_waits"] {
		t.Fatalf("waiting: %v", got)
	}
	if got := waitingRuns(runs, rec.CreatedAt.Add(2*time.Hour)); len(got) != 0 {
		t.Fatalf("waiting after the limit: %v", got)
	}
}

func TestRunNobodyHeardOfIsOrphaned(t *testing.T) {
	reg := cluster.NewRegistry()
	now := time.Now()
	reg.Register("node_a", now)
	w := newRunWatch(nil)
	w.placed("run_silent", "node_a", now)
	w.placed("run_heard", "node_a", now)
	w.Observe(budget.RunEvent{RunID: "run_heard", Type: "stdout"})
	if got := w.lost(reg, now.Add(unheardAfter-time.Minute)); len(got) != 0 {
		t.Fatalf("too early: %v", got)
	}
	if got := w.lost(reg, now.Add(unheardAfter+time.Minute)); len(got) != 1 || got[0] != "run_silent" {
		t.Fatalf("lost %v", got)
	}

	failing := w.publisher(failingPublisher{})
	_ = failing.PublishDispatch(context.Background(), "node_a", queue.DispatchTask{RunID: "run_unplaced"})
	if _, ok := w.runs["run_unplaced"]; ok {
		t.Fatal("a run that was not placed is watched")
	}
}

type failingPublisher struct{}

func (failingPublisher) PublishDispatch(context.Context, string, queue.DispatchTask) error {
	return queue.ErrNodeUnreachable
}
