// Package agentctl implements the F6 Agent Control Plane primitives.
// Task 8: Dispatcher (T6). The dispatcher tracks active agent runs
// and fans out cancellation signals to all of them. The cancel
// callback is pluggable so production wires the F7 NATS run.cancel
// publisher (see internal/approval/worker.go for the F5 escalation
// pattern that reuses the same NATS subject).
package agentctl

import (
	"context"
	"sort"
	"sync"
)

// Dispatcher tracks active agent runs and fans out suspend signals.
type Dispatcher struct {
	mu     sync.RWMutex
	runs   map[string]struct{}
	cancel func(context.Context, string)
}

// NewDispatcher returns an empty dispatcher. cancel is invoked for
// each affected runID; in dev mode pass nil to record-only without
// publishing.
func NewDispatcher(cancel func(context.Context, string)) *Dispatcher {
	return &Dispatcher{runs: map[string]struct{}{}, cancel: cancel}
}

// Register adds a runID to the active set.
func (d *Dispatcher) Register(runID string) {
	d.mu.Lock()
	d.runs[runID] = struct{}{}
	d.mu.Unlock()
}

// Deregister removes a runID from the active set (e.g., after a run
// completes).
func (d *Dispatcher) Deregister(runID string) {
	d.mu.Lock()
	delete(d.runs, runID)
	d.mu.Unlock()
}

// ActiveRunIDs returns a sorted snapshot of currently registered run
// IDs; safe to call concurrently with Register/Deregister.
func (d *Dispatcher) ActiveRunIDs() []string {
	d.mu.RLock()
	defer d.mu.RUnlock()
	out := make([]string, 0, len(d.runs))
	for id := range d.runs {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

// SuspendAll fans out SIGINT/cancel to every active run. The latencies
// are bounded: cancel() is invoked synchronously per run, but the
// fanout completes within O(n) of the cancel implementation. Per T6,
// the cancel path is the F7 NATS publish (≤ 100ms in production).
func (d *Dispatcher) SuspendAll(ctx context.Context, _ func(context.Context, string)) {
	// Snapshot under read lock so concurrent Deregister doesn't race.
	d.mu.RLock()
	ids := make([]string, 0, len(d.runs))
	for id := range d.runs {
		ids = append(ids, id)
	}
	d.mu.RUnlock()
	if d.cancel == nil {
		return
	}
	for _, id := range ids {
		d.cancel(ctx, id)
	}
}
