package main

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/budget"
	"github.com/aegis/aegis/internal/cluster"
	"github.com/aegis/aegis/internal/metrics"
	"github.com/aegis/aegis/internal/queue"
	"github.com/aegis/aegis/internal/stream"
	"github.com/prometheus/client_golang/prometheus/testutil"
)

type nopPublisher struct{}

func (nopPublisher) PublishDispatch(context.Context, string, queue.DispatchTask) error { return nil }

func TestRunWatchMarksRunsOfALostNode(t *testing.T) {
	reg, runs, hub, w := cluster.NewRegistry(), cluster.NewRunStateStore(), stream.NewHub(), newRunWatch(nil)
	start := time.Now()
	reg.Register("node-a", start)
	reg.Register("node-b", start.Add(time.Hour))
	pub := w.publisher(nopPublisher{})
	for run, node := range map[string]string{"lost": "node-a", "done": "node-a", "alive": "node-b"} {
		runs.SetRecord(cluster.RunRecord{RunID: run, Status: cluster.RunRunning})
		if err := pub.PublishDispatch(t.Context(), node, queue.DispatchTask{RunID: run}); err != nil {
			t.Fatal(err)
		}
	}
	runs.Set("done", cluster.RunCompleted)
	w.Observe(budget.RunEvent{RunID: "done", Type: "completed"})
	events, cancel := hub.Subscribe("lost", "", 0)
	defer cancel()
	orphaned := metrics.Default.RunsFinished.WithLabelValues("orphaned")
	before := testutil.ToFloat64(orphaned)
	status := func(id string) string { s, _ := runs.Get(id); return s }

	reg.SetOffline("node-a", start)
	w.sweep(reg, runs, hub, start.Add(10*time.Second))
	if status("lost") != cluster.RunRunning {
		t.Fatal("orphaned before three heartbeats were missed")
	}
	for range 2 {
		w.sweep(reg, runs, hub, start.Add(time.Minute))
	}
	if status("lost") != cluster.RunOrphaned || status("done") != cluster.RunCompleted || status("alive") != cluster.RunRunning {
		t.Fatalf("lost=%s done=%s alive=%s", status("lost"), status("done"), status("alive"))
	}
	if got := testutil.ToFloat64(orphaned) - before; got != 1 {
		t.Errorf("counted %v orphans, want 1", got)
	}
	select {
	case ev := <-events:
		if ev.Type != "orphaned" {
			t.Errorf("event %q", ev.Type)
		}
	default:
		t.Error("the watcher of the run was not told")
	}

	// The node comes back and the run goes on; losing it again counts again.
	runs.Set("lost", cluster.RunRunning)
	w.Observe(budget.RunEvent{RunID: "lost", Type: "stdout"})
	w.sweep(reg, runs, hub, time.Now().Add(time.Minute))
	if status("lost") != cluster.RunOrphaned {
		t.Error("a recovered run is no longer watched")
	}
}

type flakyLedger struct {
	audit.NoopLedger
	err error
}

func (l *flakyLedger) Append(context.Context, audit.Event) (int64, error) { return 1, l.err }

func TestWatchedLedgerShowsAFailingLedger(t *testing.T) {
	ops, inner := metrics.NewRegistry().Ops, &flakyLedger{}
	l := watchLedger(inner, ops)
	gap := func() float64 {
		return testutil.ToFloat64(ops.AuditLastAttempt) - testutil.ToFloat64(ops.AuditLastEvent)
	}
	inner.err = errors.New("postgres is down")
	time.Sleep(5 * time.Millisecond)
	if _, err := l.Append(t.Context(), audit.Event{}); err == nil {
		t.Fatal("the error was swallowed")
	}
	if gap() <= 0 {
		t.Error("a failed write looks like a written one")
	}
	inner.err = nil
	if _, err := l.Append(t.Context(), audit.Event{}); err != nil || gap() > 0 {
		t.Errorf("after recovery: err=%v gap=%v", err, gap())
	}
	gone, cancel := context.WithCancel(t.Context())
	cancel()
	inner.err = context.Canceled
	time.Sleep(5 * time.Millisecond)
	_, _ = l.Append(gone, audit.Event{})
	if gap() > 0 {
		t.Error("a caller that left counts as a failing ledger")
	}
}
