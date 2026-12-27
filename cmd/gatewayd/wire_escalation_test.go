package main

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/approval"
	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/capability"
)

type memEscalationStore struct {
	mu    sync.Mutex
	items map[string]capability.Approval
}

func (m *memEscalationStore) Create(_ context.Context, a capability.Approval) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.items == nil {
		m.items = map[string]capability.Approval{}
	}
	m.items[a.ID] = a
	return nil
}

func (m *memEscalationStore) Get(_ context.Context, id string) (capability.Approval, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	a, ok := m.items[id]
	if !ok {
		return capability.Approval{}, errors.New("not found")
	}
	return a, nil
}

func (m *memEscalationStore) Update(_ context.Context, a capability.Approval) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.items[a.ID] = a
	return nil
}

func (m *memEscalationStore) List(_ context.Context, state capability.ApprovalState, ws string) ([]capability.Approval, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []capability.Approval
	for _, a := range m.items {
		if state != "" && a.State != state {
			continue
		}
		if ws != "" && a.WorkspaceID != ws {
			continue
		}
		out = append(out, a)
	}
	return out, nil
}

func (m *memEscalationStore) PendingIDs(_ context.Context) ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var ids []string
	for id, a := range m.items {
		if a.State == capability.ApprovalPending {
			ids = append(ids, id)
		}
	}
	return ids, nil
}

type recordingLedger struct {
	audit.Ledger
	mu     sync.Mutex
	events []audit.Event
}

func (l *recordingLedger) Append(_ context.Context, ev audit.Event) (int64, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.events = append(l.events, ev)
	return int64(len(l.events)), nil
}

func (l *recordingLedger) Close() error { return nil }

type recordingNotifier struct {
	mu     sync.Mutex
	events []string
}

func (n *recordingNotifier) Send(_ context.Context, wsID, eventType string, _ []byte) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.events = append(n.events, wsID+":"+eventType)
	return nil
}

func TestEscalationSourceUsesRealCreatedAtAndTransitions(t *testing.T) {
	now := time.Now()
	store := &memEscalationStore{
		items: map[string]capability.Approval{
			"apr_fresh": {
				ID:          "apr_fresh",
				WorkspaceID: "ws_1",
				PrincipalID: "usr_a",
				Action:      "shell.exec",
				State:       capability.ApprovalPending,
				CreatedAt:   now.Add(-1 * time.Hour),
				ExpiresAt:   now.Add(23 * time.Hour),
			},
			"apr_mgr": {
				ID:          "apr_mgr",
				WorkspaceID: "ws_1",
				PrincipalID: "usr_a",
				Action:      "shell.exec",
				State:       capability.ApprovalPending,
				CreatedAt:   now.Add(-5 * time.Hour),
				ExpiresAt:   now.Add(19 * time.Hour),
			},
			"apr_deny": {
				ID:          "apr_deny",
				WorkspaceID: "ws_1",
				PrincipalID: "usr_a",
				Action:      "shell.exec",
				State:       capability.ApprovalPending,
				CreatedAt:   now.Add(-25 * time.Hour),
				ExpiresAt:   now.Add(23 * time.Hour),
			},
			"apr_expired": {
				ID:          "apr_expired",
				WorkspaceID: "ws_1",
				PrincipalID: "usr_a",
				Action:      "shell.exec",
				State:       capability.ApprovalPending,
				CreatedAt:   now.Add(-25 * time.Hour),
				ExpiresAt:   now.Add(-1 * time.Hour),
			},
			"apr_zero": {
				ID:          "apr_zero",
				WorkspaceID: "ws_1",
				PrincipalID: "usr_a",
				Action:      "shell.exec",
				State:       capability.ApprovalPending,
				// CreatedAt intentionally zero: must be skipped, never auto-denied.
			},
		},
	}

	stages := approval.NewStageStore()
	source := &approval.SourceFromStore{
		Store:    store,
		Stages:   stages,
		BaseTime: escalationBaseTime(store),
	}

	refs, err := source.Pending(t.Context())
	if err != nil {
		t.Fatalf("Pending: %v", err)
	}
	if len(refs) != 4 {
		t.Fatalf("got %d refs, want 4 (apr_zero skipped)", len(refs))
	}

	ledger := &recordingLedger{}
	notifier := &recordingNotifier{}
	tr := escalationTransition(store, ledger, notifier)
	eng := approval.NewEscalationEngine(nil, nil)

	for _, ref := range refs {
		next := eng.NextStage(t.Context(), ref.Base, ref.Stage, now)
		if next == ref.Stage {
			continue
		}
		stages.Set(ref.ID, next)
		tr(t.Context(), ref.ID, ref.Stage, next)
	}

	if got := stages.Get("apr_fresh"); got != approval.StageReminder {
		t.Errorf("apr_fresh stage = %s, want %s", got, approval.StageReminder)
	}
	if got := stages.Get("apr_mgr"); got != approval.StageManager {
		t.Errorf("apr_mgr stage = %s, want %s", got, approval.StageManager)
	}
	if got := stages.Get("apr_deny"); got != approval.StageAutoDeny {
		t.Errorf("apr_deny stage = %s, want %s", got, approval.StageAutoDeny)
	}
	if got := stages.Get("apr_expired"); got != approval.StageAutoDeny {
		t.Errorf("apr_expired stage = %s, want %s", got, approval.StageAutoDeny)
	}

	apDeny, _ := store.Get(t.Context(), "apr_deny")
	if apDeny.State != capability.ApprovalDenied {
		t.Errorf("apr_deny state = %s, want denied", apDeny.State)
	}
	apExpired, _ := store.Get(t.Context(), "apr_expired")
	if apExpired.State != capability.ApprovalExpired {
		t.Errorf("apr_expired state = %s, want expired", apExpired.State)
	}
	apZero, _ := store.Get(t.Context(), "apr_zero")
	if apZero.State != capability.ApprovalPending {
		t.Errorf("apr_zero state = %s, want pending (must not auto-deny on missing CreatedAt)", apZero.State)
	}

	if len(notifier.events) != 1 || notifier.events[0] != "ws_1:approval.escalated" {
		t.Errorf("notifier events = %v, want [ws_1:approval.escalated]", notifier.events)
	}
	if len(ledger.events) != 3 {
		t.Fatalf("ledger events = %d, want 3 (1 escalated + 2 auto_deny)", len(ledger.events))
	}
}
