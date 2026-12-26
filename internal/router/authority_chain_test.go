package router

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/capability"
	"github.com/gofiber/fiber/v3"
)

// decisionStore is the approval store of the last delegationFixture.
var decisionStore *memoryApprovalStore

func delegationFixture(t *testing.T, ledger audit.Ledger) (*fiber.App, func(auth.Principal) string) {
	t.Helper()
	SetAdminTokenStore(capability.NewMemoryTokenStore())
	t.Cleanup(func() { SetAdminTokenStore(nil) })
	app := fiber.New()
	idp := auth.NewMockProvider([]byte("test-secret-key-32-bytes-long!!"), "iss", "aud")
	api := NewAPIGroup(app, idp, ledger)
	registerPrincipalTokenRoutes(api, ledger)
	decisionStore = newMemoryApprovalStore()
	RegisterApprovalRoutes(api, decisionStore, ledger)
	return app, func(p auth.Principal) string {
		p.Workspaces = []string{"ws_a"}
		tok, err := idp.Issue(p)
		if err != nil {
			t.Fatal(err)
		}
		return tok
	}
}

// A8: the human who gave an agent its authority may not approve what the agent
// asks for; N5: the audit row names that human.
func TestDelegatorCannotApproveAgentRequest(t *testing.T) {
	ledger := &chainLedger{}
	app, issue := delegationFixture(t, ledger)
	admin := issue(auth.Principal{ID: "usr_admin", Kind: auth.KindHuman, Flags: []string{"agent.admin.console"}})
	agent := issue(auth.Principal{ID: "agt_bot", Kind: auth.KindAgent})
	other := issue(auth.Principal{ID: "usr_other", Kind: auth.KindHuman})

	if resp := doJSON(t, app, http.MethodPost, "/api/v1/principals/agt_bot/delegate", admin, `{"workspace_id":"ws_a","scope":["agent.read"]}`); resp.StatusCode != http.StatusCreated {
		t.Fatalf("delegate: %d", resp.StatusCode)
	}
	resp := doJSON(t, app, http.MethodPost, "/api/v1/approvals", agent, `{"workspace_id":"ws_a","action":"git.push","risk_class":"write.shared"}`)
	var a capability.Approval
	if err := json.NewDecoder(resp.Body).Decode(&a); err != nil || resp.StatusCode != http.StatusCreated {
		t.Fatalf("create: %d %v", resp.StatusCode, err)
	}
	want := []string{"usr_admin", "agt_bot"}
	if !slices.Equal(a.AuthorityChain, want) {
		t.Fatalf("approval chain %v want %v", a.AuthorityChain, want)
	}
	if got := ledger.last("POST /api/v1/approvals"); !slices.Equal(got, want) {
		t.Errorf("audit chain %v want %v", got, want)
	}
	path := "/api/v1/approvals/" + a.ID + "/decision"
	if resp := doJSON(t, app, http.MethodPost, path, admin, `{"decision":"approve"}`); resp.StatusCode != http.StatusForbidden {
		t.Errorf("delegator approved: %d want 403", resp.StatusCode)
	}
	if resp := doJSON(t, app, http.MethodPost, path, other, `{"decision":"approve"}`); resp.StatusCode != http.StatusOK {
		t.Errorf("independent approver: %d want 200", resp.StatusCode)
	}
}

func TestDelegateCannotExceedParent(t *testing.T) {
	app, issue := delegationFixture(t, audit.NoopLedger{})
	admin := issue(auth.Principal{ID: "usr_admin", Kind: auth.KindHuman, Flags: []string{"agent.admin.console"}})
	delegate := func(body string) (int, capability.TokenRecord) {
		t.Helper()
		resp := doJSON(t, app, http.MethodPost, "/api/v1/principals/agt_bot/delegate", admin, body)
		var out struct {
			Record capability.TokenRecord `json:"record"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&out)
		return resp.StatusCode, out.Record
	}
	code, parent := delegate(`{"workspace_id":"ws_a","scope":["agent.read"],"risk_class":"read","ttl_seconds":600}`)
	if code != http.StatusCreated {
		t.Fatalf("parent: %d", code)
	}
	child := func(extra string) string {
		return strings.Replace(`{"scope":["agent.read"],"parent_token_id":"ID",`+extra+`}`, "ID", parent.TokenID, 1)
	}
	if code, _ := delegate(child(`"workspace_id":"ws_a","risk_class":"destructive"`)); code != http.StatusUnprocessableEntity {
		t.Errorf("higher risk class: %d want 422", code)
	}
	if code, _ := delegate(child(`"workspace_id":"ws_b","risk_class":"read"`)); code != http.StatusUnprocessableEntity {
		t.Errorf("other workspace: %d want 422", code)
	}
	code, got := delegate(child(`"workspace_id":"ws_a","risk_class":"read","ttl_seconds":7200`))
	if code != http.StatusCreated || got.ExpiresAt.After(parent.ExpiresAt) {
		t.Errorf("child: %d expires %s, parent %s", code, got.ExpiresAt, parent.ExpiresAt)
	}
	expired := capability.TokenRecord{TokenID: "cap_old", SubjectID: "agt_bot", WorkspaceID: "ws_a", MaxDepth: 3,
		RiskClass: capability.RiskRead, Scope: []string{"agent.read"}, ExpiresAt: time.Now().Add(-time.Minute)}
	if err := getAdminTokenStore().Create(t.Context(), expired); err != nil {
		t.Fatal(err)
	}
	if code, _ := delegate(`{"workspace_id":"ws_a","scope":["agent.read"],"risk_class":"read","parent_token_id":"cap_old"}`); code != http.StatusConflict {
		t.Errorf("expired parent: %d want 409", code)
	}
}

type chainLedger struct {
	audit.NoopLedger
	events []audit.Event
}

func (l *chainLedger) Append(_ context.Context, ev audit.Event) (int64, error) {
	l.events = append(l.events, ev)
	return int64(len(l.events)), nil
}

func (l *chainLedger) last(action string) []string {
	for _, ev := range slices.Backward(l.events) {
		if ev.Action == action {
			return ev.AuthorityChain
		}
	}
	return nil
}
