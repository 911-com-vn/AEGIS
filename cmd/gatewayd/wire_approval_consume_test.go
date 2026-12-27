package main

import (
	"context"
	"errors"
	"testing"

	"github.com/aegis/aegis/internal/approval"
	"github.com/aegis/aegis/internal/capability"
)

type consumeRecorder struct {
	*approval.PostgresApprovalStore
	id              string
	updateWithHookN int
	rolledBack      bool
}

func (r *consumeRecorder) Consume(_ context.Context, id string) error { r.id = id; return nil }

func (r *consumeRecorder) UpdateWithHook(ctx context.Context, _ capability.Approval, hook func(context.Context) error) error {
	r.updateWithHookN++
	if hook != nil {
		if err := hook(ctx); err != nil {
			r.rolledBack = true
			return err
		}
	}
	return nil
}

// The gate must reach the real store through both wrappers.
func TestConsumeReachesWrappedStore(t *testing.T) {
	rec := &consumeRecorder{}
	store := &gateHookedApprovalStore{approvalStoreWithPending: &cardHookedApprovalStore{approvalStoreWithPending: rec}}
	if err := store.Consume(t.Context(), "apr_1"); err != nil || rec.id != "apr_1" {
		t.Errorf("reached %q, %v", rec.id, err)
	}
	if err := (&cardHookedApprovalStore{approvalStoreWithPending: approvalStoreAdapter{}}).Consume(t.Context(), "apr_1"); err == nil {
		t.Error("a store that cannot consume reported success")
	}
}

// F20-F3 atomicity: gateHookedApprovalStore MUST forward UpdateWithHook through
// cardHookedApprovalStore down to PostgresApprovalStore.UpdateWithHook so a
// failing hook rolls back the approval update and fires neither post-commit hook.
func TestGateHookedApprovalStoreForwardsUpdateWithHook(t *testing.T) {
	rec := &consumeRecorder{}
	gateFired := 0
	store := &gateHookedApprovalStore{
		approvalStoreWithPending: &cardHookedApprovalStore{approvalStoreWithPending: rec},
		hook: func(_ context.Context, _ capability.Approval) error {
			gateFired++
			return nil
		},
	}

	ap := capability.Approval{ID: "apr_f20", Action: "factory.gate", State: capability.ApprovalApproved}

	// Hook failure must roll back in the underlying store and NOT fire gate hook.
	wantErr := errors.New("f20 hook failed")
	if err := store.UpdateWithHook(t.Context(), ap, func(context.Context) error { return wantErr }); !errors.Is(err, wantErr) {
		t.Fatalf("got err %v, want %v", err, wantErr)
	}
	if rec.updateWithHookN != 1 || !rec.rolledBack {
		t.Fatalf("expected UpdateWithHook rollback on inner store, got count=%d rolledBack=%v", rec.updateWithHookN, rec.rolledBack)
	}
	if gateFired != 0 {
		t.Fatalf("gate hook fired %d times on rolled-back update, want 0", gateFired)
	}

	// Hook success must forward UpdateWithHook and fire the F16 gate hook once.
	rec.rolledBack = false
	if err := store.UpdateWithHook(t.Context(), ap, func(context.Context) error { return nil }); err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if rec.updateWithHookN != 2 || rec.rolledBack {
		t.Fatalf("expected second UpdateWithHook commit, got count=%d rolledBack=%v", rec.updateWithHookN, rec.rolledBack)
	}
	if gateFired != 1 {
		t.Fatalf("gate hook fired %d times, want 1", gateFired)
	}
}
