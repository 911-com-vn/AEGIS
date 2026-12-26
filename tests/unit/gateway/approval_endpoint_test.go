package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/capability"
	"github.com/aegis/aegis/internal/router"
	"github.com/gofiber/fiber/v3"
)

// inMemoryApprovalStore is a minimal in-memory ApprovalStore used to drive
// the approval endpoint tests without a database. It satisfies the
// router.ApprovalStore interface declared in internal/router/approval.go.
type inMemoryApprovalStore struct {
	items map[string]capability.Approval
}

func newInMemoryApprovalStore() *inMemoryApprovalStore {
	return &inMemoryApprovalStore{items: map[string]capability.Approval{}}
}

func (s *inMemoryApprovalStore) Create(_ context.Context, a capability.Approval) error {
	s.items[a.ID] = a
	return nil
}

func (s *inMemoryApprovalStore) Get(_ context.Context, id string) (capability.Approval, error) {
	a, ok := s.items[id]
	if !ok {
		return capability.Approval{}, fiber.NewError(http.StatusNotFound, "approval not found")
	}
	a.MarkExpiredIfDue()
	return a, nil
}

func (s *inMemoryApprovalStore) List(_ context.Context, state capability.ApprovalState, workspace string) ([]capability.Approval, error) {
	out := make([]capability.Approval, 0, len(s.items))
	for _, a := range s.items {
		if state != "" && string(a.State) != string(state) {
			continue
		}
		if workspace != "" && a.WorkspaceID != workspace {
			continue
		}
		a.MarkExpiredIfDue()
		out = append(out, a)
	}
	return out, nil
}

// Update is the P1-C4 addition: persist a state transition (pending →
// approved/denied/expired). The interface requires it; without it the
// approval's transition is lost on function return.
func (s *inMemoryApprovalStore) Update(_ context.Context, a capability.Approval) error {
	if _, ok := s.items[a.ID]; !ok {
		return fiber.NewError(http.StatusNotFound, "approval not found")
	}
	s.items[a.ID] = a
	return nil
}

var approvalTestIDP = auth.NewMockProvider([]byte("test-secret-key-32-bytes-long!!"), "test-issuer", "aegis-test")

func approvalTestToken(t *testing.T) string {
	t.Helper()
	tok, err := approvalTestIDP.IssueWithFlags(auth.Principal{
		ID: "usr_test", Kind: auth.KindHuman, Workspaces: []string{"ws_test"},
	}, nil)
	if err != nil {
		t.Fatalf("issue token: %v", err)
	}
	return tok
}

// TestCreateApprovalEndpoint exercises POST /api/v1/approvals end-to-end
// in-process: builds a Fiber app, mounts RegisterApprovalRoutes, POSTs a
// minimal valid body, and asserts the 201 response carries a synthesized
// approval with a pending state. (Mirrors TestMintCapabilityEndpoint.)
func TestCreateApprovalEndpoint(t *testing.T) {
	store := newInMemoryApprovalStore()
	ledger := audit.NoopLedger{}

	app := fiber.New()
	api := app.Group("/api/v1", auth.RequireBearerHandler(approvalTestIDP))
	router.RegisterApprovalRoutes(api, store, ledger)

	body, err := json.Marshal(map[string]any{
		"action":       "git.push",
		"risk_class":   "write.shared",
		"principal_id": "usr_test",
		"workspace_id": "ws_test",
	})
	if err != nil {
		t.Fatalf("marshal body: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/approvals", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+approvalTestToken(t))
	req.Header.Set("Content-Type", "application/json")

	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("app.Test: %v", err)
	}
	defer resp.Body.Close()
	respBody, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("status: got %d want 201, body: %s", resp.StatusCode, respBody)
	}
	var got capability.Approval
	if err := json.Unmarshal(respBody, &got); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if got.ID == "" {
		t.Errorf("missing approval id: %+v", got)
	}
	if got.State != capability.ApprovalPending {
		t.Errorf("state: got %q want pending", got.State)
	}
	if got.Action != "git.push" {
		t.Errorf("action: got %q", got.Action)
	}
	if got.RiskClass != capability.RiskWriteShared {
		t.Errorf("risk_class: got %q", got.RiskClass)
	}
	if got.WorkspaceID != "ws_test" {
		t.Errorf("workspace_id: got %q", got.WorkspaceID)
	}
	if got.PrincipalID != "usr_test" {
		t.Errorf("principal_id: got %q", got.PrincipalID)
	}
}
