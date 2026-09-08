// Package approval — Escalation worker (F5 Task 6, design D4)
//
// Background ticker (1 minute) that scans Pending approvals via an
// ApprovalSource, asks the EscalationEngine for the next stage, and
// applies the transition via the ApprovalSink. The transition callback
// is also invoked so listeners (audit + notifier) can fire.
//
// F5 ships the worker plumbing; cmd/gatewayd/main.go (Task 8) wires the
// real scan source backed by capability.Approval rows.
package approval

import (
	"context"
	"log"
	"sync"
	"time"
)

// ApprovalSource is read by the worker once per tick. The implementation
// returns every Pending approval that the engine might need to advance.
type ApprovalSource interface {
	Pending(ctx context.Context) ([]ApprovalRef, error)
}

// ApprovalSink is the per-approval applier the worker calls after the
// engine computes the next stage. If next == current, the sink is a no-op.
type ApprovalSink interface {
	SetStage(ctx context.Context, id string, stage Stage) error
}

// ApprovalRef is the minimal projection the worker needs.
type ApprovalRef struct {
	ID    string
	Stage Stage
	Base  time.Time // createdAt
}

// TransitionFn fires when the engine advances an approval from → to.
// Receivers may append an audit event or send a webhook notification.
// Either arg may be empty (no-op) if the worker is constructed without one.
type TransitionFn func(ctx context.Context, id string, from, to Stage)

// EscalationWorker drives the EscalationEngine on a 1-minute ticker.
type EscalationWorker struct {
	engine    *EscalationEngine
	source    ApprovalSource
	sink      ApprovalSink
	transition TransitionFn
	interval  time.Duration

	stopCh  chan struct{}
	doneCh  chan struct{}
	started sync.Once
	stopped sync.Once
}

// NewEscalationWorker constructs a worker. source/sink/transition may all
// be nil for unit tests (the worker still ticks but does nothing useful).
func NewEscalationWorker(source ApprovalSource, sink ApprovalSink, transition TransitionFn) *EscalationWorker {
	return &EscalationWorker{
		engine:     NewEscalationEngine(nil, nil),
		source:     source,
		sink:       sink,
		transition: transition,
		interval:   1 * time.Minute,
		stopCh:     make(chan struct{}),
		doneCh:     make(chan struct{}),
	}
}

// Start spawns the run goroutine. Idempotent.
func (w *EscalationWorker) Start(ctx context.Context) {
	w.started.Do(func() { go w.run(ctx) })
}

// Stop signals run to exit and blocks until done. Idempotent.
func (w *EscalationWorker) Stop() {
	w.stopped.Do(func() {
		close(w.stopCh)
		<-w.doneCh
	})
}

func (w *EscalationWorker) run(ctx context.Context) {
	defer close(w.doneCh)
	t := time.NewTicker(w.interval)
	defer t.Stop()
	w.tick(ctx) // immediate first tick
	for {
		select {
		case <-ctx.Done():
			return
		case <-w.stopCh:
			return
		case <-t.C:
			w.tick(ctx)
		}
	}
}

// tick is one scan cycle. F5.1+ may add metrics; for now it logs the
// number of approvals touched.
func (w *EscalationWorker) tick(ctx context.Context) {
	if w.source == nil {
		return
	}
	refs, err := w.source.Pending(ctx)
	if err != nil {
		log.Printf("escalation-worker: source error: %v", err)
		return
	}
	now := time.Now()
	for _, ref := range refs {
		next := w.engine.NextStage(ctx, ref.Base, ref.Stage, now)
		if next == ref.Stage {
			continue
		}
		if w.sink != nil {
			if err := w.sink.SetStage(ctx, ref.ID, next); err != nil {
				log.Printf("escalation-worker: sink.SetStage(%s): %v", ref.ID, err)
				continue
			}
		}
		if w.transition != nil {
			w.transition(ctx, ref.ID, ref.Stage, next)
		}
	}
}

// AdvanceOne is the unit-test seam: compute next + apply via the supplied
// callback. Production code uses tick() instead.
func AdvanceOne(_ context.Context, base time.Time, current Stage, now time.Time, apply func(Stage)) {
	e := NewEscalationEngine(nil, nil)
	next := e.NextStage(context.Background(), base, current, now)
	if apply != nil {
		apply(next)
	}
}
