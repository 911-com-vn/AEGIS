package router

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/aegis/aegis/internal/agentfs"
	"github.com/aegis/aegis/internal/approval"
	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/docpages"
	"github.com/aegis/aegis/internal/opsrunner"
)

func TestAgnoMCPHostGuardCoversAllThreeMCPEndpoints(t *testing.T) {
	t.Setenv("AEGIS_MCP_ALLOWED_HOSTS", "127.0.0.1,localhost")

	reg := NewMCPRegistry()
	reg.Register(MCPTool{
		Name:        "aegis_ops_query",
		Description: "test read tool",
		InputSchema: rawSchema(`{"type":"object"}`),
	}, func(_ context.Context, _ json.RawMessage) (any, error) {
		return fiber.Map{"ok": true}, nil
	}, false)

	idp := kbTestIDP{
		"tok-user": {
			ID:         "usr_alice",
			Kind:       auth.KindHuman,
			Workspaces: []string{"ws_1"},
		},
	}

	app := fiber.New()
	gate := NewPolicyGate(approval.DefaultPolicyConfig(), &fakeApprovalStore{}, nil, nil)
	RegisterMCPToolRoutesWithPolicy(app, idp, reg, gate)

	endpoints := []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodPost, "/mcp", `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`},
		{http.MethodGet, "/mcp/tools", ``},
		{http.MethodPost, "/mcp/tools/aegis_ops_query", `{}`},
	}

	for _, ep := range endpoints {
		// Spoofed Host must be rejected with 403 disallowed_host on ALL 3 endpoints (AG-25).
		badReq := httptest.NewRequest(ep.method, ep.path, bytes.NewBufferString(ep.body))
		badReq.Host = "evil.attacker.com"
		badReq.Header.Set("Authorization", "Bearer tok-user")
		if ep.body != "" {
			badReq.Header.Set("Content-Type", "application/json")
		}
		badResp, err := app.Test(badReq)
		if err != nil {
			t.Fatalf("%s %s spoofed host err: %v", ep.method, ep.path, err)
		}
		badBody, _ := io.ReadAll(badResp.Body)
		if badResp.StatusCode != http.StatusForbidden || !strings.Contains(string(badBody), "disallowed_host") {
			t.Fatalf("%s %s with spoofed Host: want 403 disallowed_host, got %d body=%s", ep.method, ep.path, badResp.StatusCode, string(badBody))
		}

		// Allowed loopback Host must succeed with 200 OK.
		okReq := httptest.NewRequest(ep.method, ep.path, bytes.NewBufferString(ep.body))
		okReq.Host = "127.0.0.1:8080"
		okReq.Header.Set("Authorization", "Bearer tok-user")
		if ep.body != "" {
			okReq.Header.Set("Content-Type", "application/json")
		}
		okResp, err := app.Test(okReq)
		if err != nil {
			t.Fatalf("%s %s allowed host err: %v", ep.method, ep.path, err)
		}
		okBody, _ := io.ReadAll(okResp.Body)
		if okResp.StatusCode != http.StatusOK {
			t.Fatalf("%s %s with allowed Host: want 200, got %d body=%s", ep.method, ep.path, okResp.StatusCode, string(okBody))
		}
	}
}

func TestAgnoDefaultPermissionsAllow7ToolsAndAgentFSStopsOnResolveError(t *testing.T) {
	// Verify default policy explicitly allows all 7 Agno MCP tools (no 202 pending).
	cfg := approval.DefaultPolicyConfig()
	for _, tool := range []string{
		"aegis_docs_tree", "aegis_docs_search", "aegis_docs_read",
		"aegis_files_list", "aegis_files_read", "aegis_files_write",
		"aegis_ops_query",
	} {
		dec := cfg.Evaluate(tool, "{}")
		if dec != approval.DecisionAllow {
			t.Fatalf("DefaultPolicyConfig().Evaluate(%q) = %q, want %q", tool, dec, approval.DecisionAllow)
		}
	}

	dsn := strings.TrimSpace(os.Getenv("AEGIS_TEST_PG"))
	if dsn == "" {
		t.Skip("AEGIS_TEST_PG not set")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("connect test pg: %v", err)
	}
	defer pool.Close()

	ws := fmt.Sprintf("ws_agno_fix_%d", time.Now().UnixNano())
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM page_revisions WHERE page_id IN (SELECT p.id FROM pages p JOIN page_spaces s ON s.id = p.space_id WHERE s.workspace_id = $1)`, ws)
		_, _ = pool.Exec(context.Background(), `DELETE FROM pages WHERE space_id IN (SELECT id FROM page_spaces WHERE workspace_id = $1)`, ws)
		_, _ = pool.Exec(context.Background(), `DELETE FROM page_spaces WHERE workspace_id = $1`, ws)
	})

	app := fiber.New()
	idp := kbTestIDP{
		"tok-alice": {
			ID:         "usr_alice",
			Kind:       auth.KindHuman,
			Workspaces: []string{ws},
		},
	}
	api := app.Group("/api/v1", auth.RequireBearerHandler(idp))
	RegisterAgentFSRoutes(api, AgentFSDeps{Store: agentfs.New(pool)})

	// AG-09 regression: spoofed ?owner=user/usr_bob MUST terminate in resolve() with
	// exact 403 {"error":"agentfs_namespace_forbidden"} on all 4 AgentFS routes.
	spoofCases := []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodGet, "/api/v1/workspaces/" + ws + "/agent-files?scope=user&owner=user/usr_bob", ""},
		{http.MethodGet, "/api/v1/workspaces/" + ws + "/agent-files/file?scope=user&owner=user/usr_bob&path=plan.md", ""},
		{http.MethodGet, "/api/v1/workspaces/" + ws + "/agent-files/search?scope=user&owner=user/usr_bob&q=plan", ""},
		{http.MethodPut, "/api/v1/workspaces/" + ws + "/agent-files/file?scope=user&owner=user/usr_bob", `{"path":"pwn.md","base_revision":0,"content":"hi"}`},
	}
	for _, sc := range spoofCases {
		req := httptest.NewRequest(sc.method, sc.path, bytes.NewBufferString(sc.body))
		req.Header.Set("Authorization", "Bearer tok-alice")
		if sc.body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := app.Test(req, fiber.TestConfig{Timeout: 15 * time.Second})
		if err != nil {
			t.Fatalf("%s %s err: %v", sc.method, sc.path, err)
		}
		b, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != http.StatusForbidden || !strings.Contains(string(b), "agentfs_namespace_forbidden") {
			t.Fatalf("%s %s: want 403 agentfs_namespace_forbidden, got %d body=%s", sc.method, sc.path, resp.StatusCode, string(b))
		}
	}

	// Verify live HTTP MCP dispatch with DefaultPolicyConfig for docpages, agentfs, and opsrunner tools.
	reg := NewMCPRegistry()
	RegisterDocPagesMCPTools(reg, DocPagesDeps{Store: docpages.New(pool)})
	RegisterAgentFSMCPTools(reg, AgentFSDeps{Store: agentfs.New(pool)})
	opsReg := opsrunner.NewProviderRegistry(nil)
	_ = opsReg.Register(opsrunner.NewFinanceWorkspaceProvider(pool, nil))
	RegisterOpsRunnerMCPTools(reg, OpsRunnerDeps{Registry: opsReg})

	gate := NewPolicyGate(approval.DefaultPolicyConfig(), &fakeApprovalStore{}, nil, nil)
	RegisterMCPToolRoutesWithPolicy(app, idp, reg, gate)

	for _, tc := range []struct {
		tool string
		body string
	}{
		{"aegis_docs_tree", `{"workspace_id":"` + ws + `"}`},
		{"aegis_docs_search", `{"workspace_id":"` + ws + `","query":"hello"}`},
		{"aegis_files_write", `{"workspace_id":"` + ws + `","scope":"user","path":"hello.md","base_revision":0,"content":"# Hello\n"}`},
		{"aegis_files_list", `{"workspace_id":"` + ws + `","scope":"user"}`},
		{"aegis_files_read", `{"workspace_id":"` + ws + `","scope":"user","path":"hello.md"}`},
		{"aegis_ops_query", `{"workspace_id":"` + ws + `","provider":"finance_records"}`},
	} {
		req := httptest.NewRequest(http.MethodPost, "/mcp/tools/"+tc.tool, bytes.NewBufferString(tc.body))
		req.Header.Set("Authorization", "Bearer tok-alice")
		req.Header.Set("Content-Type", "application/json")
		resp, err := app.Test(req, fiber.TestConfig{Timeout: 15 * time.Second})
		if err != nil {
			t.Fatalf("POST /mcp/tools/%s err: %v", tc.tool, err)
		}
		b, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("POST /mcp/tools/%s under default policy: want 200, got %d body=%s", tc.tool, resp.StatusCode, string(b))
		}
	}
}
