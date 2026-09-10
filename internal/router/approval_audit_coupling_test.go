// internal/router/approval_audit_coupling_test.go
//
// The invariant this file exists to protect:
//
//	Every approval decision the API reports as SUCCESSFUL must have been
//	written to the audit ledger first.
//
// Why it matters here more than elsewhere: migration
// db/migrations/0008_drop_immutable_triggers.sql deliberately DROPPED the
// BEFORE UPDATE/DELETE triggers on `approvals` and `capabilities` (they made
// decisions impossible to persist; the immutable invariant is correct only for
// `audit_ledger`). Approvals are therefore a MUTABLE table with no database-level
// tamper protection, and the tamper-evident ledger is the only forensic record
// of who decided what. Verified against the live dev database: the only triggers
// present are audit_ledger_no_update / audit_ledger_no_delete.
//
// Before this file there was no test asserting the coupling at all: the only
// `approval.*` references in tests were in notifier_test.go.
package router

import (
	"context"
	"errors"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/capability"
	"github.com/gofiber/fiber/v3"
)

// ---------- test doubles ----------

// recordingLedger captures every appended event; `fail` makes Append fail so the
// un-audited path can be exercised.
type recordingLedger struct {
	mu     sync.Mutex
	events []audit.Event
	fail   error
}

func (l *recordingLedger) Append(_ context.Context, ev audit.Event) (int64, error) {
	if l.fail != nil {
		return 0, l.fail
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.events = append(l.events, ev)
	return int64(len(l.events)), nil
}

func (l *recordingLedger) Replay(context.Context, int64, int) ([]audit.Event, error) {
	return nil, nil
}

func (l *recordingLedger) ReplayChain(context.Context, int64, int) ([]audit.ChainRow, error) {
	return nil, nil
}

func (l *recordingLedger) Close() error { return nil }

func (l *recordingLedger) snapshot() []audit.Event {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]audit.Event(nil), l.events...)
}

// memoryApprovalStore is an in-memory ApprovalStore so the test exercises the
// ROUTE contract rather than a persistence backend.
type memoryApprovalStore struct {
	mu      sync.Mutex
	items   map[string]capability.Approval
	updates []capability.Approval
}

func newMemoryApprovalStore(as ...capability.Approval) *memoryApprovalStore {
	s := &memoryApprovalStore{items: map[string]capability.Approval{}}
	for _, a := range as {
		s.items[a.ID] = a
	}
	return s
}

func (s *memoryApprovalStore) Create(_ context.Context, a capability.Approval) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.items[a.ID] = a
	return nil
}

func (s *memoryApprovalStore) Get(_ context.Context, id string) (capability.Approval, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	a, ok := s.items[id]
	if !ok {
		return capability.Approval{}, errors.New("approval " + id + " not found")
	}
	return a, nil
}

func (s *memoryApprovalStore) List(_ context.Context, _ capability.ApprovalState, _ string) ([]capability.Approval, error) {
	return nil, nil
}

func (s *memoryApprovalStore) Update(_ context.Context, a capability.Approval) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.items[a.ID] = a
	s.updates = append(s.updates, a)
	return nil
}

func (s *memoryApprovalStore) updateCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.updates)
}

// ---------- harness ----------

const auditCouplingTestKey = "test-secret-key-32-bytes-long!!"

// newApprovalApp mounts the F4 approval routes behind the real bearer
// middleware, so auth.PrincipalFrom returns a genuine verified principal
// (N4 requires the decider to differ from the requester).
func newApprovalApp(t *testing.T, store ApprovalStore, ledger audit.Ledger, decider string) *fiber.App {
	t.Helper()
	idp := auth.NewMockProvider([]byte(auditCouplingTestKey), "test-issuer", "aegis-test")
	tok, err := idp.Issue(auth.Principal{
		ID:         decider,
		Kind:       auth.KindHuman,
		Workspaces: []string{"ws_a"},
		Flags:      []string{"agent.approve.write.shared"},
		ExpiresAt:  time.Now().Add(time.Hour),
	})
	if err != nil {
		t.Fatalf("issue token: %v", err)
	}
	app := fiber.New()
	api := app.Group("/api/v1", auth.RequireBearerHandler(idp))
	RegisterApprovalRoutes(api, store, ledger)
	_ = tok
	return app
}

// postDecision issues POST /api/v1/approvals/:id/decision with a bearer token
// and returns the response status.
func postDecision(t *testing.T, app *fiber.App, id, decider, body string) int {
	t.Helper()
	idp := auth.NewMockProvider([]byte(auditCouplingTestKey), "test-issuer", "aegis-test")
	tok, err := idp.Issue(auth.Principal{
		ID:         decider,
		Kind:       auth.KindHuman,
		Workspaces: []string{"ws_a"},
		Flags:      []string{"agent.approve.write.shared"},
		ExpiresAt:  time.Now().Add(time.Hour),
	})
	if err != nil {
		t.Fatalf("issue token: %v", err)
	}
	req := httptest.NewRequest("POST", "/api/v1/approvals/"+id+"/decision", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	_ = resp.Body.Close()
	return resp.StatusCode
}

func pendingApproval() capability.Approval {
	return capability.Approval{
		ID:          "apr_coupling",
		TaskID:      "tsk_1",
		RunID:       "run_1",
		PrincipalID: "usr_requester", // N4: decider must differ
		WorkspaceID: "ws_a",
		Action:      "deploy",
		RiskClass:   capability.RiskWriteShared,
		State:       capability.ApprovalPending,
		ExpiresAt:   time.Now().Add(time.Hour),
		CreatedAt:   time.Now(),
	}
}

// ---------- tests ----------

func TestApprovalDecisionAppendsExactlyOneAuditRow(t *testing.T) {
	store := newMemoryApprovalStore(pendingApproval())
	ledger := &recordingLedger{}
	app := newApprovalApp(t, store, ledger, "usr_decider")

	code := postDecision(t, app, "apr_coupling", "usr_decider", `{"decision":"approve","reason":"lgtm"}`)
	if code != fiber.StatusOK {
		t.Fatalf("approve: got %d want 200", code)
	}

	events := ledger.snapshot()
	if len(events) != 1 {
		t.Fatalf("expected exactly 1 audit row for the decision, got %d (%+v)", len(events), events)
	}
	ev := events[0]
	if ev.Action != "approval.approve" {
		t.Errorf("audit action = %q, want approval.approve", ev.Action)
	}
	if ev.ApprovalID != "apr_coupling" {
		t.Errorf("audit approval_id = %q, want apr_coupling", ev.ApprovalID)
	}
	if ev.PrincipalID != "usr_decider" {
		t.Errorf("audit principal_id = %q, want usr_decider (the decider, not the requester)", ev.PrincipalID)
	}
	if ev.WorkspaceID != "ws_a" {
		t.Errorf("audit workspace_id = %q, want ws_a", ev.WorkspaceID)
	}
	if store.updateCount() != 1 {
		t.Errorf("store.Update called %d times, want 1", store.updateCount())
	}
}

// TestApprovalDecisionFailsClosedWhenAuditUnavailable encodes the invariant in
// this file's header: a decision the ledger cannot record must NOT be reported
// as successful, and must not be persisted either.
func TestApprovalDecisionFailsClosedWhenAuditUnavailable(t *testing.T) {
	store := newMemoryApprovalStore(pendingApproval())
	ledger := &recordingLedger{fail: errors.New("ledger down")}
	app := newApprovalApp(t, store, ledger, "usr_decider")

	code := postDecision(t, app, "apr_coupling", "usr_decider", `{"decision":"approve","reason":"lgtm"}`)

	if code == fiber.StatusOK {
		t.Errorf("decision reported SUCCESS while the audit ledger was unavailable — " +
			"an un-audited approval decision is exactly what the chain of trust must prevent")
	}
	if got := store.updateCount(); got != 0 {
		t.Errorf("store.Update called %d times despite audit failure; the decision must not be persisted", got)
	}
	if len(ledger.snapshot()) != 0 {
		t.Errorf("ledger recorded %d events although Append was failing", len(ledger.snapshot()))
	}
}

// A denied decision must be audited just as an approved one is — the denial is
// equally part of the authority record.
func TestApprovalDenyIsAudited(t *testing.T) {
	store := newMemoryApprovalStore(pendingApproval())
	ledger := &recordingLedger{}
	app := newApprovalApp(t, store, ledger, "usr_decider")

	code := postDecision(t, app, "apr_coupling", "usr_decider", `{"decision":"deny","reason":"no"}`)
	if code != fiber.StatusOK {
		t.Fatalf("deny: got %d want 200", code)
	}
	events := ledger.snapshot()
	if len(events) != 1 || events[0].Action != "approval.deny" {
		t.Fatalf("expected one approval.deny audit row, got %+v", events)
	}
}
