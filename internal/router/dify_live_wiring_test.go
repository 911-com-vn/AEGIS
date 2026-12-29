package router

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/cluster"
	"github.com/aegis/aegis/internal/factory/externalagent"
	"github.com/aegis/aegis/internal/sandbox/snapshot"
	"github.com/gofiber/fiber/v3"
)

func difyTestApp(p auth.Principal) *fiber.App {
	app := fiber.New()
	app.Use(func(c fiber.Ctx) error {
		c.Locals("auth.principal", p)
		return c.Next()
	})
	return app
}

func TestSandboxOpsRoutesEndToEnd(t *testing.T) {
	p := auth.Principal{ID: "usr_adm", Kind: auth.KindHuman, Flags: []string{"agent.admin.console"}, Workspaces: []string{"ws_a"}}
	app := difyTestApp(p)
	api := app.Group("/api/v1")
	RegisterSandboxOpsRoutes(api, SandboxOpsDeps{
		Tunnels:      NewJobTunnelManager(t.TempDir()),
		Latch:        &cluster.SuspendLatch{},
		Snapshots:    &snapshot.Manager{},
		SnapshotRoot: t.TempDir(),
	})

	// Create tunnel (never exposes raw token).
	req := httptest.NewRequest(http.MethodPost, "/api/v1/job-tunnels/", nil)
	resp, err := app.Test(req)
	if err != nil || resp.StatusCode != http.StatusCreated {
		t.Fatalf("create tunnel: status=%v err=%v", resp, err)
	}
	var out struct {
		TunnelID string `json:"tunnel_id"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&out)
	if out.TunnelID == "" {
		t.Fatal("missing tunnel_id")
	}
	// Admit check & reopen.
	if resp, _ := app.Test(httptest.NewRequest(http.MethodPost, "/api/v1/system/suspend/admit-check", nil)); resp.StatusCode != http.StatusOK {
		t.Fatalf("admit-check status=%d", resp.StatusCode)
	}
	// Save snapshot returns zstd bytes.
	snapReq := httptest.NewRequest(http.MethodPost, "/api/v1/system/snapshot/save", bytes.NewBufferString(`{}`))
	snapReq.Header.Set("Content-Type", "application/json")
	resp, err = app.Test(snapReq)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("snapshot save status=%d err=%v", resp.StatusCode, err)
	}
}

func TestDifyEvalTraceHITLAndNormalizeRoutes(t *testing.T) {
	p := auth.Principal{ID: "usr_adm", Kind: auth.KindHuman, Flags: []string{"agent.admin.console"}, Workspaces: []string{"ws_a"}}
	app := difyTestApp(p)
	api := app.Group("/api/v1")
	RegisterDifyEvalTraceHITLRoutes(api, nil)

	// DF-20: 4-rubric scoring.
	body := `{"raw_output":"{\"task_completion\":{\"goal_satisfaction\":{\"applicable\":true,\"score\":1,\"reason\":\"ok\"}},\"trajectory_quality\":{\"progress_and_coherence\":{\"applicable\":true,\"score\":0.8,\"reason\":\"ok\"}},\"tool_selection\":{\"required_capability_coverage\":{\"applicable\":true,\"score\":1,\"reason\":\"ok\"}},\"tool_arguments\":{\"schema_conformance\":{\"applicable\":true,\"score\":0.9,\"reason\":\"ok\"}},\"summary\":\"good\"}","steps":["s1"]}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/eval/agent-4rubric/score", bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	if resp, err := app.Test(req); err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("df20 score status=%d err=%v", resp.StatusCode, err)
	}

	// DF-21: canonical trace ID creation.
	req = httptest.NewRequest(http.MethodPost, "/api/v1/system/traces/deliveries", bytes.NewBufferString(`{"root_id":"run_1","unit_key":"s1","provider":"otel"}`))
	req.Header.Set("Content-Type", "application/json")
	if resp, err := app.Test(req); err != nil || resp.StatusCode != http.StatusCreated {
		t.Fatalf("df21 trace status=%d err=%v", resp.StatusCode, err)
	}

	// DF-23: pure IM directory planner.
	req = httptest.NewRequest(http.MethodPost, "/api/v1/identity/directory/plan", bytes.NewBufferString(`{"workspace_id":"ws_a","provider":"slack","entries":[{"ProviderUserID":"u1","DisplayName":"A","Email":"a@x.com"}]}`))
	req.Header.Set("Content-Type", "application/json")
	if resp, err := app.Test(req); err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("df23 directory plan status=%d err=%v", resp.StatusCode, err)
	}

	// DF-24: condition normalizer.
	req = httptest.NewRequest(http.MethodPost, "/api/v1/factories/normalize-condition", bytes.NewBufferString(`{"operator":">=","value":10}`))
	req.Header.Set("Content-Type", "application/json")
	if resp, err := app.Test(req); err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("df24 normalize status=%d err=%v", resp.StatusCode, err)
	}

	// DF-12/DF-13: External agents status, invocations & rollup.
	svc := externalagent.NewService(externalagent.RuntimeFlags{Enabled: true, DrainWhileDisabled: true})
	RegisterExternalAgentRoutes(api, svc)
	if resp, _ := app.Test(httptest.NewRequest(http.MethodGet, "/api/v1/external-agents/status", nil)); resp.StatusCode != http.StatusOK {
		t.Fatalf("external-agents status=%d", resp.StatusCode)
	}
}
