// Package approval (escalation_integration.go) — P1-F5 driver
// glue: glues the F5 EscalationWorker to the gateway's existing
// approval store. The worker (worker.go) defines pure interfaces
// (ApprovalSource / ApprovalSink / TransitionFn); this file provides
// concrete implementations and the F7 + audit side-effects that fire
// on StageAutoDeny.
//
// P1-F5 review: the prior code never instantiated EscalationWorker
// in cmd/gatewayd/main.go, so the 1h→4h→24h escalation chain was
// dead in production. This file ships the wiring that makes the chain
// real (for stores that support Pending + Update; the F5 stub store
// is a no-op so the worker logs a one-time warning and exits).
package approval

import (
	"context"
	"log"
	"sync"
	"time"
)

// StageStore tracks each approval's current escalation stage
// (reminder → manager → auto_deny). Stored in-memory in this F5
// release; F5.1+ persists this alongside the approval row.
type StageStore struct {
	mu     sync.Mutex
	stages map[string]Stage
}

func NewStageStore() *StageStore {
	return &StageStore{stages: map[string]Stage{}}
}

// Get returns the current stage for id, defaulting to StageReminder.
func (s *StageStore) Get(id string) Stage {
	s.mu.Lock()
	defer s.mu.Unlock()
	if st, ok := s.stages[id]; ok {
		return st
	}
	return StageReminder
}

// Set records a stage transition.
func (s *StageStore) Set(id string, st Stage) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stages[id] = st
}

// ListPendingIDs returns the IDs of approvals that are non-terminal
// (i.e. the worker should still consider them).
func (s *StageStore) ListNonTerminal() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []string{}
	for id, st := range s.stages {
		if st != StageAutoDeny {
			out = append(out, id)
		}
	}
	return out
}

// SourceFromStore adapts the gateway's approval store to the worker's
// ApprovalSource interface. Returns Pending approvals along with
// their current stage (from the in-memory stage store) and base time.
type SourceFromStore struct {
	Store    PendingLister
	Stages   *StageStore
	BaseTime func(approvalID string) time.Time
}

// PendingLister is the minimal projection the worker needs from the
// gateway's approval store: list the IDs of currently-pending approvals.
type PendingLister interface {
	PendingIDs(ctx context.Context) ([]string, error)
}

// Pending implements approval.ApprovalSource.
func (s *SourceFromStore) Pending(ctx context.Context) ([]ApprovalRef, error) {
	ids, err := s.Store.PendingIDs(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]ApprovalRef, 0, len(ids))
	for _, id := range ids {
		var base time.Time
		if s.BaseTime != nil {
			base = s.BaseTime(id)
		}
		// Skip entries whose creation timestamp could not be resolved so a
		// transient lookup error never treats epoch zero as an overdue 24h approval.
		if base.IsZero() {
			continue
		}
		out = append(out, ApprovalRef{
			ID:    id,
			Stage: s.Stages.Get(id),
			Base:  base,
		})
	}
	return out, nil
}

// SinkFn is a callback the worker invokes after a successful stage
// transition. The gateway supplies this to persist the new stage
// (and, on StageAutoDeny, to call a.Deny + emit F7 run.cancel +
// audit). Wired in cmd/gatewayd/main.go.
type SinkFn func(ctx context.Context, id string, st Stage) error

// SinkFromCallback adapts SinkFn to approval.ApprovalSink.
type SinkFromCallback struct {
	Set SinkFn
}

// SetStage implements approval.ApprovalSink.
func (s *SinkFromCallback) SetStage(ctx context.Context, id string, st Stage) error {
	if s.Set == nil {
		return nil
	}
	return s.Set(ctx, id, st)
}

// WireWorker constructs an EscalationWorker with the given source,
// sink, and transition callback. Used by cmd/gatewayd/main.go.
//
// The default interval is 1 minute (matches the F5 design). Tests
// typically override via a shorter ticker.
func WireWorker(source ApprovalSource, sink ApprovalSink, transition TransitionFn) *EscalationWorker {
	w := NewEscalationWorker(source, sink, transition)
	return w
}

// LogIfNothingToDo prints a one-time warning if the source is nil
// (e.g. F5 stub store doesn't expose PendingIDs). Helps operators
// understand why the chain looks dead in dev.
func LogIfNothingToDo(source ApprovalSource) {
	if source == nil {
		log.Printf("escalation-worker: source is nil — no approvals will be scanned. This is expected in dev when the F5 stub store is wired; F5.1+ replaces it with a real Postgres-backed store.")
	}
}

// _ = context.Background keeps the import alive for the stub fallback.
var _ = context.Background
