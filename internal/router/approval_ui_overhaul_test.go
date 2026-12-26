package router

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/capability"
	"github.com/gofiber/fiber/v3"
)

type overhaulMemApprovalStore struct {
	mu    sync.Mutex
	items map[string]capability.Approval
}

func newOverhaulMemApprovalStore() *overhaulMemApprovalStore {
	return &overhaulMemApprovalStore{items: map[string]capability.Approval{}}
}

func (s *overhaulMemApprovalStore) Create(_ context.Context, a capability.Approval) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.items[a.ID] = a
	return nil
}

func (s *overhaulMemApprovalStore) Get(_ context.Context, id string) (capability.Approval, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	a, ok := s.items[id]
	if !ok {
		return capability.Approval{}, errApprovalNotFoundTest
	}
	return a, nil
}

var errApprovalNotFoundTest = fiber.NewError(http.StatusNotFound, "not found")

func (s *overhaulMemApprovalStore) List(_ context.Context, state capability.ApprovalState, ws string) ([]capability.Approval, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []capability.Approval
	for _, a := range s.items {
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

func (s *overhaulMemApprovalStore) Update(_ context.Context, a capability.Approval) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.items[a.ID] = a
	return nil
}

func setupOverhaulApp(t *testing.T) (*fiber.App, *auth.MockProvider, *overhaulMemApprovalStore) {
	t.Helper()
	idp := auth.NewMockProvider([]byte("overhaul-secret-32-bytes-long!!!!"), "iss", "aud")
	store := newOverhaulMemApprovalStore()
	app := fiber.New()
	api := NewAPIGroup(app, idp, audit.NoopLedger{})
	RegisterApprovalRoutes(api, store, audit.NoopLedger{})
	return app, idp, store
}

func doOverhaulJSON(t *testing.T, app *fiber.App, method, path, tok string, body any) (int, map[string]any) {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		_ = json.NewEncoder(&buf).Encode(body)
	}
	req := httptest.NewRequest(method, path, &buf)
	req.Header.Set("Content-Type", "application/json")
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	resp, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

func TestMeEndpointAndGetApprovalByIDWorkspaceScoped(t *testing.T) {
	app, idp, store := setupOverhaulApp(t)
	tokA, _ := idp.Issue(auth.Principal{ID: "usr_a", Kind: auth.KindHuman, Workspaces: []string{"ws_a"}, Flags: []string{"agent.approve.write_shared"}, ExpiresAt: time.Now().Add(time.Hour)})
	tokB, _ := idp.Issue(auth.Principal{ID: "usr_b", Kind: auth.KindHuman, Workspaces: []string{"ws_b"}, ExpiresAt: time.Now().Add(time.Hour)})

	st, me := doOverhaulJSON(t, app, http.MethodGet, "/api/v1/me", tokA, nil)
	if st != http.StatusOK || me["id"] != "usr_a" || me["kind"] != "human" {
		t.Fatalf("GET /me = %d %+v", st, me)
	}

	_ = store.Create(context.Background(), capability.Approval{
		ID:          "apr_ws_a",
		PrincipalID: "agt_1",
		WorkspaceID: "ws_a",
		Action:      "shell.exec",
		RiskClass:   capability.RiskEgress,
		State:       capability.ApprovalPending,
		Payload:     map[string]any{"command": "curl https://example.com"},
		ExpiresAt:   time.Now().Add(time.Hour),
		CreatedAt:   time.Now(),
	})

	st, got := doOverhaulJSON(t, app, http.MethodGet, "/api/v1/approvals/apr_ws_a", tokA, nil)
	if st != http.StatusOK {
		t.Fatalf("GET /approvals/apr_ws_a (ws_a) = %d %+v", st, got)
	}
	if got["CommandHash"] == "" || got["RiskClass"] != "egress" {
		t.Fatalf("expected CommandHash & egress, got %+v", got)
	}

	st, _ = doOverhaulJSON(t, app, http.MethodGet, "/api/v1/approvals/apr_ws_a", tokB, nil)
	if st != http.StatusNotFound {
		t.Fatalf("expected 404 across workspace, got %d", st)
	}
}

func TestDecisionBindingHashNonceAndDestructiveConfirm(t *testing.T) {
	app, idp, _ := setupOverhaulApp(t)
	tokHuman, _ := idp.Issue(auth.Principal{ID: "usr_reviewer", Kind: auth.KindHuman, Workspaces: []string{"ws_1"}, ExpiresAt: time.Now().Add(time.Hour)})

	tokAgent, _ := idp.Issue(auth.Principal{ID: "agt_worker", Kind: auth.KindAgent, Workspaces: []string{"ws_1"}, ExpiresAt: time.Now().Add(time.Hour)})

	st, created := doOverhaulJSON(t, app, http.MethodPost, "/api/v1/approvals", tokAgent, map[string]any{
		"action":       "db.drop",
		"risk_class":   "destructive",
		"principal_id": "agt_worker",
		"workspace_id": "ws_1",
		"payload":      map[string]any{"command": "DROP TABLE tmp_x"},
	})
	if st != http.StatusCreated {
		t.Fatalf("create = %d %+v", st, created)
	}
	id := created["ID"].(string)
	hash := created["CommandHash"].(string)
	nonce := created["Nonce"].(string)
	if hash == "" || nonce == "" {
		t.Fatalf("expected generated hash & nonce, got %+v", created)
	}

	// Hash mismatch -> 409
	st, body := doOverhaulJSON(t, app, http.MethodPost, "/api/v1/approvals/"+id+"/decision", tokHuman, map[string]any{
		"decision":     "approve",
		"command_hash": "deadbeef",
		"nonce":        nonce,
		"confirm_text": "APPROVE " + id,
	})
	if st != http.StatusConflict || body["code"] != "approval.hash_mismatch" {
		t.Fatalf("expected hash_mismatch 409, got %d %+v", st, body)
	}

	// Nonce mismatch -> 409
	st, body = doOverhaulJSON(t, app, http.MethodPost, "/api/v1/approvals/"+id+"/decision", tokHuman, map[string]any{
		"decision":     "approve",
		"command_hash": hash,
		"nonce":        "badnonce",
		"confirm_text": "APPROVE " + id,
	})
	if st != http.StatusConflict || body["code"] != "approval.nonce_mismatch" {
		t.Fatalf("expected nonce_mismatch 409, got %d %+v", st, body)
	}

	// Confirm text mismatch -> 409
	st, body = doOverhaulJSON(t, app, http.MethodPost, "/api/v1/approvals/"+id+"/decision", tokHuman, map[string]any{
		"decision":     "approve",
		"command_hash": hash,
		"nonce":        nonce,
		"confirm_text": "WRONG",
	})
	if st != http.StatusConflict || body["code"] != "approval.confirm_mismatch" {
		t.Fatalf("expected confirm_mismatch 409, got %d %+v", st, body)
	}

	// Valid strict binding -> 200
	t.Setenv("AEGIS_APPROVAL_STRICT_BINDING", "1")
	st, body = doOverhaulJSON(t, app, http.MethodPost, "/api/v1/approvals/"+id+"/decision", tokHuman, map[string]any{
		"decision": "approve",
	})
	if st != http.StatusConflict || body["code"] != "approval.hash_required" {
		t.Fatalf("expected hash_required under strict mode, got %d %+v", st, body)
	}

	st, body = doOverhaulJSON(t, app, http.MethodPost, "/api/v1/approvals/"+id+"/decision", tokHuman, map[string]any{
		"decision":     "approve",
		"command_hash": hash,
		"nonce":        nonce,
		"confirm_text": "APPROVE " + id,
	})
	if st != http.StatusOK || body["State"] != "approved" {
		t.Fatalf("expected 200 approved, got %d %+v", st, body)
	}
}

func TestAuthorizeDecisionRejectsAuthorityChainMember(t *testing.T) {
	a := capability.Approval{
		ID:             "apr_chain",
		PrincipalID:    "agt_sub",
		AuthorityChain: []string{"usr_origin", "agt_parent", "agt_sub"},
		WorkspaceID:    "ws_1",
		RiskClass:      capability.RiskWriteShared,
	}
	err := AuthorizeDecision(auth.Principal{ID: "usr_origin", Kind: auth.KindHuman, Workspaces: []string{"ws_1"}}, a)
	if err == nil {
		t.Fatal("expected self_approval error for authority_chain member")
	}
	de, ok := err.(*DecisionAuthError)
	if !ok || de.Code != CodeSelfApproval {
		t.Fatalf("expected %s, got %v", CodeSelfApproval, err)
	}
	if RiskRank(capability.RiskEgress) != 3 {
		t.Fatalf("expected RiskEgress rank 3, got %d", RiskRank(capability.RiskEgress))
	}
}
