package main

import (
	"context"
	"testing"

	"github.com/aegis/aegis/internal/approval"
)

type consumeRecorder struct {
	*approval.PostgresApprovalStore
	id string
}

func (r *consumeRecorder) Consume(_ context.Context, id string) error { r.id = id; return nil }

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
