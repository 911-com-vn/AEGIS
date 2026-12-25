package router

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/authz"
	"github.com/aegis/aegis/internal/capability"
	"github.com/aegis/aegis/internal/factory/selfimprove"
	"github.com/gofiber/fiber/v3"
)

// F20-F3 regression tests: approval<->proposal binding guard, reviewer pool
// derived from the persisted proposal, hook fail-closed 503, and the generic
// POST /approvals refusal for factory.improvement.

const f20HighWS = "ws_f20_ws"

type f20HighReviewers struct{ pool []selfimprove.Reviewer }

func (m f20HighReviewers) ReviewerPool(_ context.Context, _ string, reviewerType string, emails []string) ([]selfimprove.Reviewer, error) {
	return selfimprove.PoolFor(m.pool, reviewerType, emails), nil
}

func (m f20HighReviewers) ResolveGitHubLogin(_ context.Context, _ selfimprove.Reviewer) (string, error) {
	return "", nil
}

func f20HighMemberPool() f20HighReviewers {
	return f20HighReviewers{pool: []selfimprove.Reviewer{
		{ID: "usr_f20_reviewer", Email: "reviewer@example.com", Role: "admin", Active: true},
		{ID: "usr_f20_owner", Email: "owner@example.com", Role: "owner", Active: true},
		{ID: "usr_f20_dev", Email: "dev@example.com", Role: "member", Active: true},
	}}
}

func f20HighProposal(id string) selfimprove.Proposal {
	now := time.Now().UTC()
	return selfimprove.Proposal{
		ID: id, WorkspaceID: f20HighWS, FactoryID: "fac_f20",
		WorkerSlug: "coder", Mode: selfimprove.ModeConsole, Trigger: "manual",
		Status: selfimprove.StatusProposed, ApprovalID: "apr_f20_1",
		ReviewerType: selfimprove.ReviewerAdmins, CreatedBy: "usr_f20_author",
		CreatedAt: now, UpdatedAt: now,
	}
}

func f20HighApprovalFor(proposalID string) capability.Approval {
	return capability.Approval{
		ID: "apr_f20_1", TaskID: "imp:" + proposalID, RunID: "run_f20_1",
		PrincipalID: "usr_f20_author", WorkspaceID: f20HighWS,
		Action: selfimprove.ActionImprovement, RiskClass: capability.RiskWriteShared,
		Payload: map[string]any{"proposal_id": proposalID, "factory_id": "fac_f20"},
		State:   capability.ApprovalPending, ExpiresAt: time.Now().Add(time.Hour), CreatedAt: time.Now(),
	}
}

func f20HighHuman(id, email string) auth.Principal {
	return auth.Principal{ID: id, Kind: auth.KindHuman, Email: email, Workspaces: []string{f20HighWS}, Groups: []string{"admin"}}
}

func f20HighDeps(store *selfimprove.MemoryStore) F20Deps {
	return F20Deps{SelfImproveStore: store, Reviewers: f20HighMemberPool()}
}

func f20HighCode(t *testing.T, err error) (int, string) {
	t.Helper()
	if err == nil {
		return 0, ""
	}
	var de *DecisionAuthError
	if errors.As(err, &de) {
		return de.StatusCode, de.Code
	}
	return 0, err.Error()
}

func TestF20HighApprovalGuardBindingAndReviewerPool(t *testing.T) {
	ctx := context.Background()
	store := selfimprove.NewMemoryStore()
	if err := store.CreateProposal(ctx, f20HighProposal("imp_f20_1"), nil); err != nil {
		t.Fatal(err)
	}
	deps := f20HighDeps(store)
	a := f20HighApprovalFor("imp_f20_1")
	rev := f20HighHuman("usr_f20_reviewer", "reviewer@example.com")
	if err := F20ApprovalGuard(ctx, deps, rev, a); err != nil {
		t.Fatalf("eligible reviewer rejected: %v", err)
	}

	// Agent decider is always rejected.
	agent := auth.Principal{ID: "agt_f20_bot", Kind: auth.KindAgent, Workspaces: []string{f20HighWS}}
	if code, _ := f20HighCode(t, F20ApprovalGuard(ctx, deps, agent, a)); code != http.StatusForbidden {
		t.Fatalf("agent decider status=%d, want 403", code)
	}
	// Human outside the persisted reviewer pool (role=member, type=admins).
	if code, _ := f20HighCode(t, F20ApprovalGuard(ctx, deps, f20HighHuman("usr_f20_dev", "dev@example.com"), a)); code != http.StatusForbidden {
		t.Fatalf("out-of-pool decider status=%d, want 403", code)
	}

	cases := []struct {
		name   string
		mutate func(*capability.Approval)
	}{
		{"missing proposal_id", func(x *capability.Approval) { x.Payload = map[string]any{} }},
		{"proposal not found", func(x *capability.Approval) { x.Payload = map[string]any{"proposal_id": "imp_missing"} }},
		{"approval id mismatch", func(x *capability.Approval) { x.ID = "apr_f20_other" }},
		{"task id mismatch", func(x *capability.Approval) { x.TaskID = "imp:imp_other" }},
		{"risk class too low", func(x *capability.Approval) { x.RiskClass = capability.RiskWriteLocal }},
		{"workspace mismatch", func(x *capability.Approval) { x.WorkspaceID = "ws_other" }},
		{"factory mismatch", func(x *capability.Approval) { x.Payload["factory_id"] = "fac_other" }},
		{"expiry in the past", func(x *capability.Approval) { x.ExpiresAt = time.Now().Add(-time.Minute) }},
		{"already decided state", func(x *capability.Approval) { x.State = capability.ApprovalApproved }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			aa := f20HighApprovalFor("imp_f20_1")
			tc.mutate(&aa)
			code, c := f20HighCode(t, F20ApprovalGuard(ctx, deps, rev, aa))
			if code != http.StatusConflict {
				t.Fatalf("guard status=%d code=%s, want 409", code, c)
			}
		})
	}

	// A proposal that is no longer awaiting review cannot be decided.
	p2 := f20HighProposal("imp_f20_2")
	p2.WorkerSlug = "reviewer"
	if err := store.CreateProposal(ctx, p2, nil); err != nil {
		t.Fatal(err)
	}
	p2.Status = selfimprove.StatusPROpened
	if err := store.UpdateProposal(ctx, p2); err != nil {
		t.Fatal(err)
	}
	if code, c := f20HighCode(t, F20ApprovalGuard(ctx, deps, rev, f20HighApprovalFor("imp_f20_2"))); code != http.StatusConflict {
		t.Fatalf("already-opened proposal guard status=%d code=%s, want 409", code, c)
	}
}

func f20HighApprovalRoutesApp(t *testing.T, store ApprovalStore, ledger audit.Ledger, withDeps bool) (*fiber.App, *auth.MockProvider) {
	t.Helper()
	idp := auth.NewMockProvider([]byte(auditCouplingTestKey), "test-issuer", "aegis-test")
	app := fiber.New()
	api := app.Group("/api/v1", auth.RequireBearerHandler(idp))
	if withDeps {
		RegisterApprovalRoutesWithDeps(api, store, nil, nil, nil, ledger)
	} else {
		RegisterApprovalRoutes(api, store, ledger)
	}
	return app, idp
}

func f20HighIssue(t *testing.T, idp *auth.MockProvider, p auth.Principal) string {
	t.Helper()
	p.ExpiresAt = time.Now().Add(time.Hour)
	tok, err := idp.Issue(p)
	if err != nil {
		t.Fatalf("issue token: %v", err)
	}
	return tok
}

func f20HighPost(t *testing.T, app *fiber.App, path, token string, body any) (int, []byte) {
	t.Helper()
	b, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	out := new(bytes.Buffer)
	_, _ = out.ReadFrom(resp.Body)
	return resp.StatusCode, out.Bytes()
}

func TestF20HighApprovalDecisionHookFailsClosed503(t *testing.T) {
	ctx := context.Background()
	store := selfimprove.NewMemoryStore()
	if err := store.CreateProposal(ctx, f20HighProposal("imp_f20_1"), nil); err != nil {
		t.Fatal(err)
	}
	old := F20ApprovalDeps
	t.Cleanup(func() { F20ApprovalDeps = old })
	deps := f20HighDeps(store) // SelfImprove is nil -> hook fails with engine_unavailable
	F20ApprovalDeps = &deps

	approvalStore := newMemoryApprovalStore(f20HighApprovalFor("imp_f20_1"))
	ledger := &recordingLedger{}
	app, idp := f20HighApprovalRoutesApp(t, approvalStore, ledger, false)
	rev := f20HighHuman("usr_f20_reviewer", "reviewer@example.com")
	tok := f20HighIssue(t, idp, rev)

	status, body := f20HighPost(t, app, "/api/v1/approvals/apr_f20_1/decision", tok,
		map[string]any{"decision": "approve", "reason": "lgtm"})
	if status != http.StatusServiceUnavailable || !bytes.Contains(body, []byte("self_improvement.hook_failed")) {
		t.Fatalf("hook failure status=%d body=%s, want 503 self_improvement.hook_failed", status, body)
	}
	got, err := approvalStore.Get(ctx, "apr_f20_1")
	if err != nil {
		t.Fatal(err)
	}
	if got.State != capability.ApprovalPending || got.DecisionBy != "" {
		t.Fatalf("approval was left decided after hook failure: %+v", got)
	}
	if approvalStore.updateCount() != 2 {
		t.Fatalf("store updates=%d, want 2 (persist + compensating revert)", approvalStore.updateCount())
	}

	// Forged binding never reaches persistence.
	forged := selfimprove.NewMemoryStore()
	if err := forged.CreateProposal(ctx, f20HighProposal("imp_f20_2"), nil); err != nil {
		t.Fatal(err)
	}
	depsForget := f20HighDeps(forged)
	F20ApprovalDeps = &depsForget
	badApproval := f20HighApprovalFor("imp_f20_2")
	badApproval.Payload = map[string]any{"proposal_id": "imp_missing"}
	forgedStore := newMemoryApprovalStore(badApproval)
	app2, idp2 := f20HighApprovalRoutesApp(t, forgedStore, &recordingLedger{}, false)
	tok2 := f20HighIssue(t, idp2, rev)
	status, body = f20HighPost(t, app2, "/api/v1/approvals/apr_f20_1/decision", tok2,
		map[string]any{"decision": "approve"})
	if status != http.StatusConflict || !bytes.Contains(body, []byte("approval_binding_invalid")) {
		t.Fatalf("forged binding status=%d body=%s, want 409 approval_binding_invalid", status, body)
	}
	if forgedStore.updateCount() != 0 {
		t.Fatalf("forged decision persisted %d updates", forgedStore.updateCount())
	}

	// Direct hook call also refuses an approval that is not bound to the proposal.
	hookErr := F20ApprovalDecisionHook(ctx, depsForget, badApproval)
	if hookErr == nil {
		t.Fatal("F20ApprovalDecisionHook accepted a forged binding")
	}
}

func TestF20HighGenericApprovalCreateBlocked(t *testing.T) {
	store := newMemoryApprovalStore()
	ledger := &recordingLedger{}
	for _, withDeps := range []bool{false, true} {
		name := "RegisterApprovalRoutes"
		if withDeps {
			name = "RegisterApprovalRoutesWithDeps"
		}
		t.Run(name, func(t *testing.T) {
			app, idp := f20HighApprovalRoutesApp(t, store, ledger, withDeps)
			tok := f20HighIssue(t, idp, f20HighHuman("usr_f20_admin", "admin@example.com"))
			status, body := f20HighPost(t, app, "/api/v1/approvals", tok, map[string]any{
				"action":       selfimprove.ActionImprovement,
				"risk_class":   "write.shared",
				"principal_id": "usr_f20_author",
				"workspace_id": f20HighWS,
			})
			if status != http.StatusForbidden || !bytes.Contains(body, []byte("improvement_create_forbidden")) {
				t.Fatalf("improvement create status=%d body=%s, want 403 improvement_create_forbidden", status, body)
			}
			status, body = f20HighPost(t, app, "/api/v1/approvals", tok, map[string]any{
				"action":       "factory.gate",
				"risk_class":   "write.shared",
				"principal_id": "usr_f20_author",
				"workspace_id": f20HighWS,
			})
			if status != http.StatusForbidden || !bytes.Contains(body, []byte("gate_create_forbidden")) {
				t.Fatalf("gate create status=%d body=%s, want 403 gate_create_forbidden", status, body)
			}
		})
	}
}

// Production has no member directory: only a workspace admin may decide.
func TestF20ApprovalGuardWithoutMemberDirectory(t *testing.T) {
	ctx := context.Background()
	store := selfimprove.NewMemoryStore()
	if err := store.CreateProposal(ctx, f20HighProposal("imp_f20_1"), nil); err != nil {
		t.Fatal(err)
	}
	deps := F20Deps{SelfImproveStore: store}
	a := f20HighApprovalFor("imp_f20_1")

	admin := f20HighHuman("usr_f20_admin", "a@example.com")
	admin.Flags = []string{authz.AdminFlag}
	if err := F20ApprovalGuard(ctx, deps, admin, a); err != nil {
		t.Fatalf("workspace admin rejected: %v", err)
	}
	outsider := admin
	outsider.Workspaces = []string{"ws_other"}
	agent := admin
	agent.Kind = auth.KindAgent
	for name, p := range map[string]auth.Principal{
		"not an admin":               f20HighHuman("usr_f20_dev", "dev@example.com"),
		"admin of another workspace": outsider,
		"agent":                      agent,
	} {
		if code, _ := f20HighCode(t, F20ApprovalGuard(ctx, deps, p, a)); code != http.StatusForbidden {
			t.Errorf("%s: status=%d, want 403", name, code)
		}
	}
}

func TestF20DecisionBlockedExplainsWhyTheCallerCannotDecide(t *testing.T) {
	ctx := context.Background()
	deps := F20Deps{}
	pv := f20HighProposal("imp_blocked")
	author := f20HighHuman("usr_f20_author", "author@example.com")
	other := f20HighHuman("usr_f20_other", "other@example.com")
	other.Flags = []string{authz.AdminFlag}
	outsider := f20HighHuman("usr_f20_dev", "dev@example.com")
	outsider.Groups = nil
	for _, c := range []struct {
		who  auth.Principal
		want string
	}{{author, "self_approval"}, {other, ""}, {outsider, "reviewer_not_eligible"}} {
		if got := f20DecisionBlocked(ctx, deps, c.who, pv); got != c.want {
			t.Errorf("%s: got %q, want %q", c.who.ID, got, c.want)
		}
	}
	pv.Status = selfimprove.StatusFailed
	if got := f20DecisionBlocked(ctx, deps, author, pv); got != "" {
		t.Errorf("closed proposal: got %q", got)
	}
}
