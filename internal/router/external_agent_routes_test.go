package router

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/factory/externalagent"
	"github.com/gofiber/fiber/v3"
)

func TestExternalAgentRoutesCrossWorkspaceBlocked(t *testing.T) {
	svc := externalagent.NewService(externalagent.RuntimeFlags{Enabled: true})
	headB, _, err := svc.Create("ws_b", "AgentB", "https://example.com", "none", "", "usr_b")
	if err != nil {
		t.Fatalf("seed ws_b agent failed: %v", err)
	}

	app := fiber.New()
	api := app.Group("/api/v1", func(c fiber.Ctx) error {
		// Authenticated admin scoped ONLY to ws_a.
		c.Locals("auth.principal", auth.Principal{
			ID:         "usr_a",
			Kind:       auth.KindHuman,
			Flags:      []string{"agent.admin.console"},
			Workspaces: []string{"ws_a"},
		})
		return c.Next()
	})
	RegisterExternalAgentRoutes(api, svc)

	cases := []struct {
		method, path, body string
		want               int
	}{
		{http.MethodPost, "/api/v1/external-agents/", `{"workspace_id":"ws_b","display_name":"X","endpoint_url":"https://example.com","auth_kind":"none"}`, http.StatusForbidden},
		{http.MethodPut, "/api/v1/external-agents/" + headB.ID + "/connection", `{"expected_revision_no":1,"endpoint_url":"https://example.com","auth_kind":"none"}`, http.StatusNotFound},
		{http.MethodPost, "/api/v1/external-agents/" + headB.ID + "/rebind", `{}`, http.StatusNotFound},
		{http.MethodDelete, "/api/v1/external-agents/" + headB.ID, ``, http.StatusNotFound},
	}
	for _, tc := range cases {
		req := httptest.NewRequest(tc.method, tc.path, bytes.NewBufferString(tc.body))
		req.Header.Set("Content-Type", "application/json")
		resp, err := app.Test(req)
		if err != nil {
			t.Fatalf("%s %s failed: %v", tc.method, tc.path, err)
		}
		if resp.StatusCode != tc.want {
			t.Fatalf("%s %s status=%d want=%d", tc.method, tc.path, resp.StatusCode, tc.want)
		}
	}
	// Verify ws_b agent was NOT mutated or deleted.
	got, err := svc.Get(headB.ID)
	if err != nil || got.BindingEpoch != 1 {
		t.Fatalf("ws_b agent mutated by ws_a caller: %+v err=%v", got, err)
	}
}
