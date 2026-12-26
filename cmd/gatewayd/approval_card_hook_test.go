package main

import (
	"context"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/capability"
	"github.com/aegis/aegis/internal/router"
)

type fakePendingApprovalStore struct {
	items map[string]capability.Approval
}

func (f *fakePendingApprovalStore) Create(_ context.Context, a capability.Approval) error {
	if f.items == nil {
		f.items = map[string]capability.Approval{}
	}
	f.items[a.ID] = a
	return nil
}

func (f *fakePendingApprovalStore) Get(_ context.Context, id string) (capability.Approval, error) {
	return f.items[id], nil
}

func (f *fakePendingApprovalStore) List(_ context.Context, state capability.ApprovalState, _ string) ([]capability.Approval, error) {
	var out []capability.Approval
	for _, a := range f.items {
		if state == "" || a.State == state {
			out = append(out, a)
		}
	}
	return out, nil
}

func (f *fakePendingApprovalStore) Update(_ context.Context, a capability.Approval) error {
	f.items[a.ID] = a
	return nil
}

func (f *fakePendingApprovalStore) PendingIDs(_ context.Context) ([]string, error) {
	var ids []string
	for id, a := range f.items {
		if a.State == capability.ApprovalPending {
			ids = append(ids, id)
		}
	}
	return ids, nil
}

func TestCardHookedApprovalStore_FiresOpenAndResolvedForFactoryGate(t *testing.T) {
	prev := router.ApprovalCardHook
	defer func() { router.ApprovalCardHook = prev }()

	type hookEvent struct {
		id     string
		action string
		state  string
	}
	var events []hookEvent
	router.ApprovalCardHook = func(_ context.Context, a capability.Approval, state string) {
		events = append(events, hookEvent{id: a.ID, action: a.Action, state: state})
	}

	store := &cardHookedApprovalStore{approvalStoreWithPending: &fakePendingApprovalStore{}}
	ap := capability.Approval{
		ID:          "apr_gate_test_1",
		TaskID:      "wi:wi_1",
		WorkspaceID: "ws_default",
		PrincipalID: "system:foreman",
		Action:      "factory.gate",
		RiskClass:   capability.RiskWriteShared,
		State:       capability.ApprovalPending,
		ExpiresAt:   time.Now().Add(time.Hour),
		CreatedAt:   time.Now(),
	}
	if err := store.Create(context.Background(), ap); err != nil {
		t.Fatalf("Create: %v", err)
	}
	ap.State = capability.ApprovalApproved
	if err := store.Update(context.Background(), ap); err != nil {
		t.Fatalf("Update: %v", err)
	}

	if len(events) != 2 {
		t.Fatalf("expected 2 card hook events, got %+v", events)
	}
	if events[0] != (hookEvent{id: "apr_gate_test_1", action: "factory.gate", state: "open"}) {
		t.Fatalf("unexpected open event: %+v", events[0])
	}
	if events[1] != (hookEvent{id: "apr_gate_test_1", action: "factory.gate", state: "resolved"}) {
		t.Fatalf("unexpected resolved event: %+v", events[1])
	}
}
