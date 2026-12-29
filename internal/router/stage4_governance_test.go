package router

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"

	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/authz"
	"github.com/aegis/aegis/internal/cluster"
	"github.com/aegis/aegis/internal/factory/definition"
	"github.com/aegis/aegis/internal/queue"
)

func TestAG25MCPHostGuardRejectsForgedAndInvalidHosts(t *testing.T) {
	app := fiber.New()
	app.Post("/mcp", MCPHostGuardMiddleware([]string{"aegis.internal", "127.0.0.1"}), func(c fiber.Ctx) error {
		return c.JSON(fiber.Map{"ok": true})
	})

	// Allowed host succeeds.
	reqOK := httptest.NewRequest(http.MethodPost, "http://aegis.internal:8443/mcp", strings.NewReader(`{}`))
	respOK, err := app.Test(reqOK)
	if err != nil || respOK.StatusCode != http.StatusOK {
		t.Fatalf("allowed host status = %d err=%v", respOK.StatusCode, err)
	}

	// Disallowed host is rejected with 403 even if X-Forwarded-Host claims allowed.
	reqSpoof := httptest.NewRequest(http.MethodPost, "http://evil.example/mcp", strings.NewReader(`{}`))
	reqSpoof.Header.Set("X-Forwarded-Host", "aegis.internal")
	respSpoof, err := app.Test(reqSpoof)
	if err != nil || respSpoof.StatusCode != http.StatusForbidden {
		t.Fatalf("forged host status = %d, want 403", respSpoof.StatusCode)
	}

	// Malformed Host header is rejected with 400 (or transport error).
	reqBad := httptest.NewRequest(http.MethodPost, "http://aegis.internal/mcp", strings.NewReader(`{}`))
	reqBad.Host = "evil!host"
	respBad, err := app.Test(reqBad)
	if err != nil {
		t.Fatalf("app.Test invalid host error: %v", err)
	}
	if respBad.StatusCode != http.StatusBadRequest {
		t.Fatalf("invalid host status = %d, want 400", respBad.StatusCode)
	}
}

func TestAG25AuditApprovalOnlyAllowedForLowRiskTools(t *testing.T) {
	gov := NewMCPGovernanceStore()
	app := fiber.New()
	api := app.Group("/api/v1", func(c fiber.Ctx) error {
		c.Locals("auth.principal", auth.Principal{
			ID: "usr_admin", Kind: auth.KindHuman, Workspaces: []string{"ws_1"}, Flags: []string{authz.AdminFlag},
		})
		return c.Next()
	})
	RegisterMCPGovernanceRoutes(api, gov, nil)

	callPut := func(body map[string]any) int {
		b, _ := json.Marshal(body)
		req := httptest.NewRequest(http.MethodPut, "/api/v1/mcp/policies", bytes.NewReader(b))
		req.Header.Set("Content-Type", "application/json")
		resp, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		return resp.StatusCode
	}

	// Low-risk (read) tool MAY use audit mode.
	if st := callPut(map[string]any{
		"workspace_id": "ws_1", "server_name": "docs", "tool_name": "read_page",
		"risk_level": MCPRiskRead, "policy_action": MCPActionAudit,
	}); st != http.StatusOK {
		t.Fatalf("low-risk audit policy status = %d, want 200", st)
	}
	dec := gov.Evaluate("ws_1", "agt_1", "docs", "read_page", time.Now())
	if dec.Decision != MCPActionAudit {
		t.Fatalf("expected audit decision for low-risk tool, got %+v", dec)
	}

	// High-risk (write & destructive) tools MUST NOT select audit mode.
	for _, risk := range []string{MCPRiskWrite, MCPRiskDestructive} {
		if st := callPut(map[string]any{
			"workspace_id": "ws_1", "server_name": "git", "tool_name": "force_push",
			"risk_level": risk, "policy_action": MCPActionAudit,
		}); st != http.StatusBadRequest {
			t.Fatalf("high-risk (%s) audit policy status = %d, want 400", risk, st)
		}
	}
}

func TestAG25FactoryA2AAgentCardAndRouteValidation(t *testing.T) {
	app := fiber.New()
	var current auth.Principal
	api := app.Group("/api/v1", func(c fiber.Ctx) error {
		c.Locals("auth.principal", current)
		return c.Next()
	})
	fs := &opsFakeFactoryStore{
		factories: map[string]definition.Factory{
			"fac_pub": {ID: "fac_pub", WorkspaceID: "ws_1", Name: "Release Bot", Description: "Builds releases"},
		},
	}
	RegisterFactoryA2ACardRoute(api, fs)

	// Authorized workspace member gets valid A2A 1.0 AgentCard.
	current = auth.Principal{ID: "usr_1", Kind: auth.KindHuman, Workspaces: []string{"ws_1"}}
	resp, err := app.Test(httptest.NewRequest(http.MethodGet, "http://aegis.local/api/v1/factories/fac_pub/.well-known/agent-card.json", nil))
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("agent card status = %d err=%v", resp.StatusCode, err)
	}
	body, _ := io.ReadAll(resp.Body)
	var card A2AAgentCard
	if err := json.Unmarshal(body, &card); err != nil || card.Name != "Release Bot" || len(card.SupportedInterfaces) < 1 {
		t.Fatalf("unexpected A2A card: err=%v card=%+v", err, card)
	}

	// Cross-workspace caller gets 404.
	current = auth.Principal{ID: "usr_2", Kind: auth.KindHuman, Workspaces: []string{"ws_other"}}
	resp404, err := app.Test(httptest.NewRequest(http.MethodGet, "http://aegis.local/api/v1/factories/fac_pub/.well-known/agent-card.json", nil))
	if err != nil || resp404.StatusCode != http.StatusNotFound {
		t.Fatalf("cross-workspace agent card status = %d, want 404", resp404.StatusCode)
	}

	// ValidateMCPRoutes passes on single POST /mcp and fails when a conflicting route shadows /mcp.
	app.Post("/mcp", func(c fiber.Ctx) error { return c.SendStatus(http.StatusOK) })
	if err := ValidateMCPRoutes(app, []string{"/mcp"}); err != nil {
		t.Fatalf("ValidateMCPRoutes unexpected error: %v", err)
	}
	app.Post("/:catchall", func(c fiber.Ctx) error { return c.SendStatus(http.StatusOK) })
	if err := ValidateMCPRoutes(app, []string{"/mcp"}); err == nil {
		t.Fatalf("ValidateMCPRoutes failed to detect shadowing route POST /:catchall")
	}
}

func TestAG16PendingRunPromptEditRoute(t *testing.T) {
	runs := cluster.NewRunStateStore()
	runs.SetRecord(cluster.RunRecord{RunID: "run_q1", TaskID: "tsk_1", WorkspaceID: "ws_1", Status: cluster.RunQueued})
	prompts := queue.NewPendingPromptStore()
	prompts.Register("run_q1", "ws_1", "old prompt")

	app := fiber.New()
	api := app.Group("/api/v1", func(c fiber.Ctx) error {
		c.Locals("auth.principal", auth.Principal{ID: "usr_1", Kind: auth.KindHuman, Workspaces: []string{"ws_1"}})
		return c.Next()
	})
	RegisterPendingRunEditRoute(api, runs, prompts, nil)

	// Editing queued run succeeds.
	req := httptest.NewRequest(http.MethodPatch, "/api/v1/runs/run_q1/prompt", strings.NewReader(`{"prompt":"revised prompt"}`))
	req.Header.Set("Content-Type", "application/json")
	resp, err := app.Test(req)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("edit queued run status = %d err=%v", resp.StatusCode, err)
	}

	// Dispatch claims the run -> receives revised prompt.
	if got := prompts.ClaimForDispatch("run_q1", "old prompt"); got != "revised prompt" {
		t.Fatalf("claimed prompt = %q, want revised prompt", got)
	}

	// Subsequent edit gets 409 Conflict.
	req2 := httptest.NewRequest(http.MethodPatch, "/api/v1/runs/run_q1/prompt", strings.NewReader(`{"prompt":"too late"}`))
	req2.Header.Set("Content-Type", "application/json")
	resp2, err := app.Test(req2)
	if err != nil || resp2.StatusCode != http.StatusConflict {
		t.Fatalf("edit after dispatch claim status = %d, want 409", resp2.StatusCode)
	}
}

func TestAG22ListRoutesCarveDeniedFactoriesAndRuns(t *testing.T) {
	eng := authz.NewNativePolicyEngine(authz.DenyModeEnforce)
	eng.AddRule(authz.ScopeRule{Subject: "usr_carve", WorkspaceID: "ws_1", ResourceType: "factory", ResourceID: "*", Action: "read", Effect: authz.EffectAllow})
	eng.AddRule(authz.ScopeRule{Subject: "usr_carve", WorkspaceID: "ws_1", ResourceType: "factory", ResourceID: "fac_hidden", Action: "read", Effect: authz.EffectDeny})
	eng.AddRule(authz.ScopeRule{Subject: "usr_carve", WorkspaceID: "ws_1", ResourceType: "run", ResourceID: "run_hidden", Action: "read", Effect: authz.EffectDeny})

	prev := DefaultPolicyEngine
	DefaultPolicyEngine = eng
	t.Cleanup(func() { DefaultPolicyEngine = prev })

	// Verify run list carving through accessibleRuns + listRunSummaries.
	runs := cluster.NewRunStateStore()
	runs.SetRecord(cluster.RunRecord{RunID: "run_visible", WorkspaceID: "ws_1", Status: cluster.RunRunning})
	runs.SetRecord(cluster.RunRecord{RunID: "run_hidden", WorkspaceID: "ws_1", Status: cluster.RunRunning})

	fs := &ag22FakeFactoryStore{
		opsFakeFactoryStore: opsFakeFactoryStore{
			factories: map[string]definition.Factory{
				"fac_visible": {ID: "fac_visible", WorkspaceID: "ws_1", Name: "Public Factory"},
				"fac_hidden":  {ID: "fac_hidden", WorkspaceID: "ws_1", Name: "Secret Payroll Factory"},
			},
		},
	}

	app := fiber.New()
	api := app.Group("/api/v1", func(c fiber.Ctx) error {
		c.Locals("auth.principal", auth.Principal{ID: "usr_carve", Kind: auth.KindHuman, Workspaces: []string{"ws_1"}})
		return c.Next()
	})
	api.Get("/factories", func(c fiber.Ctx) error { return factoryList(c, fs) })
	api.Get("/runs", func(c fiber.Ctx) error {
		items, err := listRunSummaries(c, runs, nil)
		if err != nil {
			return err
		}
		return c.JSON(fiber.Map{"items": items})
	})

	// Scan both list endpoints: denied factory & denied run names/IDs MUST NOT appear.
	for _, tc := range []struct {
		url    string
		wantIn string
		banOut string
	}{
		{"/api/v1/factories", "fac_visible", "fac_hidden"},
		{"/api/v1/runs", "run_visible", "run_hidden"},
	} {
		resp, err := app.Test(httptest.NewRequest(http.MethodGet, tc.url, nil))
		if err != nil || resp.StatusCode != http.StatusOK {
			t.Fatalf("%s status=%d err=%v", tc.url, resp.StatusCode, err)
		}
		raw, _ := io.ReadAll(resp.Body)
		body := string(raw)
		if !strings.Contains(body, tc.wantIn) || strings.Contains(body, tc.banOut) {
			t.Fatalf("%s leaked denied item or omitted visible item: %s", tc.url, body)
		}
	}
}

type ag22FakeFactoryStore struct {
	opsFakeFactoryStore
}

func (s *ag22FakeFactoryStore) ListFactories(_ context.Context, workspaces []string, _ string, _ int) ([]definition.Factory, string, error) {
	wsSet := map[string]bool{}
	for _, w := range workspaces {
		wsSet[w] = true
	}
	var out []definition.Factory
	for _, f := range s.factories {
		if wsSet[f.WorkspaceID] {
			out = append(out, f)
		}
	}
	return out, "", nil
}
