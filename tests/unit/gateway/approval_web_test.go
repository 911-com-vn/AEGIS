package gateway

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/aegis/aegis/internal/capability"
	"github.com/aegis/aegis/internal/router"
	"github.com/gofiber/fiber/v3"
)

// TestApprovalWebUIList verifies that the /admin/approvals HTML UI is
// mounted by RegisterApprovalRoutesUI and renders a "Pending approvals"
// heading for an in-memory store. The route is intentionally anonymous
// per F4 design D3 — internal admin only — so the test does not exercise
// any auth middleware.
//
// Adapted from the plan's TestApprovalWebUIList (Fiber v2) to Fiber v3
// so it compiles in this repo and exercises the real RegisterApprovalRoutesUI
// function (so the test fails with "undefined" before the implementation).
func TestApprovalWebUIList(t *testing.T) {
	store := newInMemoryApprovalStore()

	app := fiber.New()
	router.RegisterApprovalRoutesUI(app, store)

	req := httptest.NewRequest(http.MethodGet, "/admin/approvals", nil)
	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("app.Test: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status: got %d want 200", resp.StatusCode)
	}
	body, _ := io.ReadAll(resp.Body)
	if !contains(string(body), "Pending approvals") {
		t.Errorf("expected body to contain 'Pending approvals', got: %s", string(body))
	}
}

// TestApprovalWebUIListWithPendingRow seeds the store with one pending
// approval and asserts the rendered HTML includes its ID + Approve / Deny
// buttons. This guards the html/template range + form rendering.
func TestApprovalWebUIListWithPendingRow(t *testing.T) {
	store := newInMemoryApprovalStore()
	store.items["apr_seed_001"] = capability.Approval{
		ID:          "apr_seed_001",
		PrincipalID: "usr_test",
		WorkspaceID: "ws_test",
		Action:      "git.push",
		RiskClass:   capability.RiskWriteShared,
		State:       capability.ApprovalPending,
	}

	app := fiber.New()
	router.RegisterApprovalRoutesUI(app, store)

	req := httptest.NewRequest(http.MethodGet, "/admin/approvals", nil)
	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("app.Test: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status: got %d want 200", resp.StatusCode)
	}
	body, _ := io.ReadAll(resp.Body)
	if !contains(string(body), "apr_seed_001") {
		t.Errorf("expected body to contain approval id, got: %s", string(body))
	}
	if !contains(string(body), "Approve") {
		t.Error("expected body to contain Approve button")
	}
	if !contains(string(body), "Deny") {
		t.Error("expected body to contain Deny button")
	}
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
