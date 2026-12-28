package router

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/authz"
	"github.com/gofiber/fiber/v3"
)

func TestPrivacyIdentityRoutes_PrivateStealthAndLowTrustBrokerDeny(t *testing.T) {
	idp := auth.NewMockProvider([]byte("privacy-test-secret-key-32-bytes"), "iss", "aud")
	app := fiber.New()
	lookup := memWorkItemLookup{
		"wi_1": {ID: "wi_1", FactoryID: "fac_1", WorkspaceID: "ws_a", CreatedBy: "usr_alice"},
	}
	store := NewPrivacyIdentityStore()
	RegisterPrivacyIdentityRoutes(NewAPIGroup(app, idp, audit.NoopLedger{}), lookup, store, audit.NoopLedger{})

	aliceTok, _ := idp.Issue(auth.Principal{ID: "usr_alice", Kind: auth.KindHuman, Workspaces: []string{"ws_a"}})
	bobTok, _ := idp.Issue(auth.Principal{ID: "usr_bob", Kind: auth.KindHuman, Workspaces: []string{"ws_a"}})
	agentTok, _ := idp.Issue(auth.Principal{ID: "agt_1", Kind: auth.KindAgent, Workspaces: []string{"ws_a"}, Flags: []string{authz.ScopeWorkItemWrite}})

	do := func(method, path, tok string, body any) int {
		var buf bytes.Buffer
		if body != nil {
			_ = json.NewEncoder(&buf).Encode(body)
		}
		req := httptest.NewRequest(method, path, &buf)
		req.Header.Set("Authorization", "Bearer "+tok)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := app.Test(req)
		if err != nil {
			t.Fatalf("app.Test: %v", err)
		}
		defer resp.Body.Close()
		return resp.StatusCode
	}

	// Agent cannot alter privacy (R17).
	if code := do(http.MethodPut, "/api/v1/work-items/wi_1/privacy", agentTok, map[string]any{"visibility": "private"}); code != http.StatusForbidden {
		t.Fatalf("expected 403 for agent privacy edit, got %d", code)
	}
	// Alice marks wi_1 private & low-trust without Bob.
	if code := do(http.MethodPut, "/api/v1/work-items/wi_1/privacy", aliceTok, map[string]any{"visibility": "private", "trust_tier": "low"}); code != http.StatusOK {
		t.Fatalf("expected 200 for Alice privacy update, got %d", code)
	}
	// Bob in same workspace gets 404 stealth on private work item.
	if code := do(http.MethodGet, "/api/v1/work-items/wi_1/privacy", bobTok, nil); code != http.StatusNotFound {
		t.Fatalf("expected 404 stealth for non-member Bob, got %d", code)
	}
	// Low-trust work item is denied GitHub broker credentials.
	if code := do(http.MethodPost, "/api/v1/internal/github-broker/credential", aliceTok, map[string]any{"work_item_id": "wi_1"}); code != http.StatusForbidden {
		t.Fatalf("expected 403 for low-trust github broker credential, got %d", code)
	}
}
