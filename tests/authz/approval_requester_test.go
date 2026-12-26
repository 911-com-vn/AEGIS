package authz_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/capability"
	"github.com/aegis/aegis/internal/router"
	"github.com/gofiber/fiber/v3"
)

// N4: self-approval must stay blocked even when the requester tries to file the
// approval under another name.
func TestApprovalRequesterCannotBeForged(t *testing.T) {
	for name, register := range map[string]func(fiber.Router, router.ApprovalStore){
		"baseline": func(api fiber.Router, st router.ApprovalStore) {
			router.RegisterApprovalRoutes(api, st, audit.NoopLedger{})
		},
		"with deps": func(api fiber.Router, st router.ApprovalStore) {
			router.RegisterApprovalRoutesWithDeps(api, st, nil, nil, nil, audit.NoopLedger{})
		},
	} {
		t.Run(name, func(t *testing.T) {
			idp := auth.NewMockProvider([]byte("test-secret-key-32-bytes-long!!"), "test-issuer", "aegis-test")
			store := &s7Store{items: map[string]capability.Approval{}}
			app := fiber.New()
			register(app.Group("/api/v1", auth.RequireBearerHandler(idp)), store)
			tok, err := idp.IssueWithFlags(auth.Principal{ID: "usr_mallory", Kind: auth.KindHuman, Workspaces: []string{"ws_test"}}, nil)
			if err != nil {
				t.Fatal(err)
			}
			post := func(path, body string) *http.Response {
				req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
				req.Header.Set("Authorization", "Bearer "+tok)
				resp, err := app.Test(req)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { resp.Body.Close() })
				return resp
			}

			forged := post("/api/v1/approvals", `{"action":"deploy","risk_class":"destructive","workspace_id":"ws_test","principal_id":"usr_alice"}`)
			if forged.StatusCode != http.StatusForbidden || len(store.items) != 0 {
				t.Fatalf("forged requester: status=%d stored=%d, want 403 and 0", forged.StatusCode, len(store.items))
			}

			created := post("/api/v1/approvals", `{"action":"deploy","risk_class":"destructive","workspace_id":"ws_test"}`)
			var a capability.Approval
			if err := json.NewDecoder(created.Body).Decode(&a); err != nil {
				t.Fatal(err)
			}
			if created.StatusCode != http.StatusCreated || a.PrincipalID != "usr_mallory" {
				t.Fatalf("create: status=%d principal=%q, want 201 usr_mallory", created.StatusCode, a.PrincipalID)
			}

			if got := post("/api/v1/approvals/"+a.ID+"/decision", `{"decision":"approve"}`); got.StatusCode != http.StatusForbidden {
				t.Fatalf("self-approval: status=%d, want 403", got.StatusCode)
			}
		})
	}
}
