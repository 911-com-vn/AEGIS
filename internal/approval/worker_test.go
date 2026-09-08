package approval

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestWorkerStartStop(t *testing.T) {
	w := NewEscalationWorker(nil, nil, nil)
	w.Start(context.Background())
	time.Sleep(50 * time.Millisecond)
	w.Stop()
}

func TestWorkerAdvancesStaleApproval(t *testing.T) {
	// 5h old: reminder → manager.
	called := Stage("") // sentinel: empty means not set
	AdvanceOne(context.Background(),
		time.Now().Add(-5*time.Hour),
		StageReminder,
		time.Now(),
		func(next Stage) { called = next },
	)
	if called != StageManager {
		t.Errorf("5h stale: got %v want %v", called, StageManager)
	}
}

func TestWorkerSkipsFreshApproval(t *testing.T) {
	called := Stage("not-called")
	AdvanceOne(context.Background(),
		time.Now().Add(-30*time.Minute),
		StageReminder,
		time.Now(),
		func(next Stage) { called = next },
	)
	if called != StageReminder {
		t.Errorf("30m fresh: got %v want %v", called, StageReminder)
	}
}

type stubSource struct {
	refs []ApprovalRef
	err  error
}

func (s *stubSource) Pending(_ context.Context) ([]ApprovalRef, error) {
	return s.refs, s.err
}

type stubSink struct {
	sets map[string]Stage
	err  error
}

func newStubSink() *stubSink { return &stubSink{sets: map[string]Stage{}} }
func (s *stubSink) SetStage(_ context.Context, id string, st Stage) error {
	if s.err != nil {
		return s.err
	}
	s.sets[id] = st
	return nil
}

func TestWorkerTickAdvancesAllStale(t *testing.T) {
	source := &stubSource{refs: []ApprovalRef{
		{ID: "apr_1", Stage: StageReminder, Base: time.Now().Add(-5 * time.Hour)},
		{ID: "apr_2", Stage: StageReminder, Base: time.Now().Add(-30 * time.Minute)}, // fresh → skip
		{ID: "apr_3", Stage: StageReminder, Base: time.Now().Add(-25 * time.Hour)}, // → auto_deny
	}}
	sink := newStubSink()
	transitions := 0
	w := NewEscalationWorker(source, sink, func(_ context.Context, _ string, _, to Stage) {
		transitions++
		if to == StageAutoDeny {
			// mismatched expectation handled below
		}
	})
	w.tick(context.Background())

	if sink.sets["apr_1"] != StageManager {
		t.Errorf("apr_1: got %v want %v", sink.sets["apr_1"], StageManager)
	}
	if _, ok := sink.sets["apr_2"]; ok {
		t.Errorf("apr_2 should be untouched (still reminder)")
	}
	if sink.sets["apr_3"] != StageAutoDeny {
		t.Errorf("apr_3: got %v want %v", sink.sets["apr_3"], StageAutoDeny)
	}
	if transitions != 2 {
		t.Errorf("transitions: got %d want 2", transitions)
	}
}

func TestWorkerTickLogsSourceError(t *testing.T) {
	source := &stubSource{err: errors.New("db down")}
	w := NewEscalationWorker(source, newStubSink(), nil)
	// Should not panic; just logs.
	w.tick(context.Background())
}

func TestWorkerTickNilSourceIsSafe(t *testing.T) {
	w := NewEscalationWorker(nil, newStubSink(), nil)
	w.tick(context.Background()) // source nil → no-op
}
