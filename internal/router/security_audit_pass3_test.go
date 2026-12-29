package router

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/aegis/aegis/internal/agentfs"
	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/authz"
	"github.com/aegis/aegis/internal/factory/definition"
	"github.com/aegis/aegis/internal/factory/externalagent"
	"github.com/aegis/aegis/internal/pages"
	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

type memAuthzRuleStore struct {
	rules map[string][]AuthzRule
}

func (m *memAuthzRuleStore) ListRules(_ context.Context, ws string) ([]AuthzRule, error) {
	return append([]AuthzRule(nil), m.rules[ws]...), nil
}

func (m *memAuthzRuleStore) AddRule(_ context.Context, r AuthzRule) (AuthzRule, error) {
	m.rules[r.WorkspaceID] = append(m.rules[r.WorkspaceID], r)
	return r, nil
}

func (m *memAuthzRuleStore) DeleteRule(_ context.Context, ws, id string) error {
	list := m.rules[ws]
	for i, r := range list {
		if r.ID == id {
			m.rules[ws] = append(list[:i], list[i+1:]...)
			return nil
		}
	}
	return ErrAuthzRuleNotFound
}

func TestSEC3_1_AuthzRulesCrossTenantAndAgentSelfUnlockBlocked(t *testing.T) {
	store := &memAuthzRuleStore{
		rules: map[string][]AuthzRule{
			"ws_b": {{ID: "azr_b1", WorkspaceID: "ws_b", Subject: "usr_x", ResourceType: "factory", ResourceID: "fac_b", Action: "*"}},
			"ws_a": {{ID: "azr_a1", WorkspaceID: "ws_a", Subject: "agt_self", ResourceType: "factory", ResourceID: "fac_a", Action: "*"}},
		},
	}

	var current auth.Principal
	var lastAuditWS string
	app := fiber.New()
	api := app.Group("/api/v1", func(c fiber.Ctx) error {
		c.Locals("auth.principal", current)
		err := c.Next()
		if v, ok := c.Locals("audit.workspace_id").(string); ok {
			lastAuditWS = v
		}
		return err
	})
	RegisterAuthzRuleRoutes(api, store, func() string { return "enforce" }, func(context.Context) {})

	// 1. Human admin scoped ONLY to ws_a must be denied (404) on ws_b GET/POST/DELETE.
	current = auth.Principal{ID: "usr_a", Kind: auth.KindHuman, Flags: []string{authz.AdminFlag}, Workspaces: []string{"ws_a"}}
	for _, tc := range []struct {
		method, path, body string
	}{
		{http.MethodGet, "/api/v1/workspaces/ws_b/authz/rules", ""},
		{http.MethodPost, "/api/v1/workspaces/ws_b/authz/rules", `{"subject":"usr_x","resource_type":"factory","resource_id":"fac_b","action":"read"}`},
		{http.MethodDelete, "/api/v1/workspaces/ws_b/authz/rules/azr_b1", ""},
	} {
		req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
		req.Header.Set("Content-Type", "application/json")
		resp, err := app.Test(req)
		if err != nil {
			t.Fatalf("%s %s err=%v", tc.method, tc.path, err)
		}
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("cross-tenant %s %s status=%d want 404", tc.method, tc.path, resp.StatusCode)
		}
	}
	if len(store.rules["ws_b"]) != 1 {
		t.Fatalf("ws_b deny rules were mutated cross-tenant: %+v", store.rules["ws_b"])
	}

	// 2. Agent carrying AdminFlag MUST NOT read/create/delete deny rules (prevents self-unlock).
	current = auth.Principal{ID: "agt_self", Kind: auth.KindAgent, Flags: []string{authz.AdminFlag}, Workspaces: []string{"ws_a"}}
	for _, tc := range []struct {
		method, path, body string
	}{
		{http.MethodGet, "/api/v1/workspaces/ws_a/authz/rules", ""},
		{http.MethodPost, "/api/v1/workspaces/ws_a/authz/rules", `{"subject":"usr_a","resource_type":"factory","resource_id":"fac_a","action":"*"}`},
		{http.MethodDelete, "/api/v1/workspaces/ws_a/authz/rules/azr_a1", ""},
	} {
		req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
		req.Header.Set("Content-Type", "application/json")
		resp, err := app.Test(req)
		if err != nil {
			t.Fatalf("agent %s %s err=%v", tc.method, tc.path, err)
		}
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("agent %s %s status=%d want 403", tc.method, tc.path, resp.StatusCode)
		}
	}
	if len(store.rules["ws_a"]) != 1 {
		t.Fatalf("agent deleted/mutated its own deny rule: %+v", store.rules["ws_a"])
	}

	// 3. Human admin in ws_a succeeds and records audit.workspace_id.
	current = auth.Principal{ID: "usr_a", Kind: auth.KindHuman, Flags: []string{authz.AdminFlag}, Workspaces: []string{"ws_a"}}
	lastAuditWS = ""
	resp, err := app.Test(httptest.NewRequest(http.MethodGet, "/api/v1/workspaces/ws_a/authz/rules", nil))
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("authorized ws_a GET status=%v err=%v", resp, err)
	}
	if lastAuditWS != "ws_a" {
		t.Fatalf("audit.workspace_id = %q, want ws_a", lastAuditWS)
	}
}

func TestSEC3_3a_ExternalAgentsReconcilePendingTenantScoped(t *testing.T) {
	svc := externalagent.NewService(externalagent.RuntimeFlags{Enabled: true, DrainWhileDisabled: true})
	headA, _, err := svc.Create("ws_a", "AgentA", "https://a.example", "none", "", "usr_a")
	if err != nil {
		t.Fatal(err)
	}
	headB, _, err := svc.Create("ws_b", "AgentB", "https://b.example", "none", "", "usr_b")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CreateInvocationCtx(context.Background(), headA.ID, "idem_a", "", externalagent.WaitPending, nil, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CreateInvocationCtx(context.Background(), headB.ID, "idem_b", "", externalagent.WaitPending, nil, nil); err != nil {
		t.Fatal(err)
	}

	app := difyTestApp(auth.Principal{
		ID: "usr_a", Kind: auth.KindHuman, Flags: []string{authz.AdminFlag}, Workspaces: []string{"ws_a"},
	})
	RegisterExternalAgentRoutes(app.Group("/api/v1"), svc)

	resp, err := app.Test(httptest.NewRequest(http.MethodGet, "/api/v1/external-agents/reconcile/pending", nil))
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("reconcile/pending status=%v err=%v", resp, err)
	}
	var out struct {
		Items []externalagent.Invocation `json:"items"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	if len(out.Items) != 1 || out.Items[0].WorkspaceID != "ws_a" {
		t.Fatalf("expected only ws_a invocation, got %+v", out.Items)
	}
}

func TestSEC3_3b_Eval4RubricBlocksAgentAndHITLBlocksCrossTenant(t *testing.T) {
	var current auth.Principal
	app := fiber.New()
	api := app.Group("/api/v1", func(c fiber.Ctx) error {
		c.Locals("auth.principal", current)
		return c.Next()
	})
	RegisterDifyEvalTraceHITLRoutes(api, nil)

	// Agent carrying AdminFlag cannot forge 4-rubric eval scores.
	current = auth.Principal{ID: "agt_1", Kind: auth.KindAgent, Flags: []string{authz.AdminFlag}, Workspaces: []string{"ws_a"}}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/eval/agent-4rubric/score", strings.NewReader(`{"raw_output":"{}"}`))
	req.Header.Set("Content-Type", "application/json")
	resp, err := app.Test(req)
	if err != nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("agent 4rubric score status=%v err=%v, want 403", resp.StatusCode, err)
	}

	// Admin scoped ONLY to ws_a cannot create HITL forms in ws_b.
	current = auth.Principal{ID: "usr_a", Kind: auth.KindHuman, Flags: []string{authz.AdminFlag}, Workspaces: []string{"ws_a"}}
	req2 := httptest.NewRequest(http.MethodPost, "/api/v1/hitl/forms", strings.NewReader(`{"workspace_id":"ws_b","channel":"console"}`))
	req2.Header.Set("Content-Type", "application/json")
	resp2, err := app.Test(req2)
	if err != nil || resp2.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-tenant HITL form status=%v err=%v, want 403", resp2.StatusCode, err)
	}
}

func TestSEC3_4_FileScannerFallbackClientBlocksRedirect(t *testing.T) {
	var redirectHits atomic.Int32
	sink := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		redirectHits.Add(1)
		_, _ = w.Write([]byte(`{"status":"clean"}`))
	}))
	defer sink.Close()

	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, sink.URL+"/steal", http.StatusFound)
	}))
	defer redirector.Close()

	// Construct HTTPFileScanner directly with nil Client to exercise fallback path.
	scanner := &HTTPFileScanner{Endpoint: redirector.URL, APIKey: "secret-scan-token"}
	verdict := scanner.Scan(context.Background(), ScanTarget{Name: "a.txt", Content: []byte("hello")})
	if verdict.Status != ScanStatusUnavailable {
		t.Fatalf("expected unavailable verdict on 302 redirect, got %+v", verdict)
	}
	if redirectHits.Load() != 0 {
		t.Fatalf("fallback HTTPFileScanner followed redirect (%d hits), leaking Authorization header", redirectHits.Load())
	}
}

type countingPagesDB struct {
	calls atomic.Int32
}

func (db *countingPagesDB) Exec(context.Context, string, ...any) (pgconn.CommandTag, error) {
	db.calls.Add(1)
	return pgconn.CommandTag{}, nil
}
func (db *countingPagesDB) Query(context.Context, string, ...any) (pgx.Rows, error) {
	db.calls.Add(1)
	return nil, pgx.ErrNoRows
}
func (db *countingPagesDB) QueryRow(context.Context, string, ...any) pgx.Row {
	db.calls.Add(1)
	return nil
}
func (db *countingPagesDB) Begin(context.Context) (pgx.Tx, error) {
	db.calls.Add(1)
	return nil, pgx.ErrNoRows
}

func TestSEC3_7_AgentFSWorkItemScopeFailClosedAndDenyRuleEnforced(t *testing.T) {
	eng := authz.NewNativePolicyEngine(authz.DenyModeEnforce)
	eng.AddRule(authz.ScopeRule{
		Subject: "usr_a", WorkspaceID: "ws_a", ResourceType: "factory", ResourceID: "fac_denied", Action: "read", Effect: authz.EffectDeny,
	})
	prevEngine := DefaultPolicyEngine
	DefaultPolicyEngine = eng
	t.Cleanup(func() { DefaultPolicyEngine = prevEngine })

	db := &countingPagesDB{}
	app := fiber.New()
	api := app.Group("/api/v1", func(c fiber.Ctx) error {
		c.Locals("auth.principal", auth.Principal{ID: "usr_a", Kind: auth.KindHuman, Workspaces: []string{"ws_a"}})
		return c.Next()
	})
	RegisterAgentFSRoutes(api, AgentFSDeps{
		Store: agentfs.Store{Pages: pages.Store{DB: db}},
		WorkItemLookup: func(_ context.Context, ws, wiID string) (string, bool, error) {
			if ws == "ws_a" && wiID == "wi_denied" {
				return "fac_denied", true, nil
			}
			return "", false, nil
		},
	})

	// 0. Cross-workspace request must fail closed (404) and NEVER hit DB.
	resp0, err := app.Test(httptest.NewRequest(http.MethodGet, "/api/v1/workspaces/ws_b/agent-files", nil))
	if err != nil || resp0.StatusCode != http.StatusNotFound {
		t.Fatalf("cross-ws agentfs status=%v err=%v, want 404", resp0.StatusCode, err)
	}

	// 1. Cross-workspace / unknown work_item_id must fail closed with 404.
	resp1, err := app.Test(httptest.NewRequest(http.MethodGet, "/api/v1/workspaces/ws_a/agent-files?scope=workitem&work_item_id=wi_ws_b", nil))
	if err != nil || resp1.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown/cross-ws workitem status=%v err=%v, want 404", resp1.StatusCode, err)
	}

	// 2. Work item belonging to a denied factory must fail closed with 404.
	resp2, err := app.Test(httptest.NewRequest(http.MethodGet, "/api/v1/workspaces/ws_a/agent-files?scope=workitem&work_item_id=wi_denied", nil))
	if err != nil || resp2.StatusCode != http.StatusNotFound {
		t.Fatalf("denied-factory workitem status=%v err=%v, want 404", resp2.StatusCode, err)
	}

	// 3. Unknown scope must be rejected with 400.
	resp3, err := app.Test(httptest.NewRequest(http.MethodGet, "/api/v1/workspaces/ws_a/agent-files?scope=arbitrary", nil))
	if err != nil || resp3.StatusCode != http.StatusBadRequest {
		t.Fatalf("invalid scope status=%v err=%v, want 400", resp3.StatusCode, err)
	}

	// 4. Nil WorkItemLookup AND nil ResourceOwnerHook must fail closed (404), never open.
	prevHook := ResourceOwnerHook
	ResourceOwnerHook = nil
	t.Cleanup(func() { ResourceOwnerHook = prevHook })
	appNoLookup := fiber.New()
	apiNoLookup := appNoLookup.Group("/api/v1", func(c fiber.Ctx) error {
		c.Locals("auth.principal", auth.Principal{ID: "usr_a", Kind: auth.KindHuman, Workspaces: []string{"ws_a"}})
		return c.Next()
	})
	RegisterAgentFSRoutes(apiNoLookup, AgentFSDeps{Store: agentfs.Store{Pages: pages.Store{DB: db}}})
	resp4, err := appNoLookup.Test(httptest.NewRequest(http.MethodGet, "/api/v1/workspaces/ws_a/agent-files?scope=workitem&work_item_id=wi_any", nil))
	if err != nil || resp4.StatusCode != http.StatusNotFound {
		t.Fatalf("nil-lookup workitem status=%v err=%v, want 404", resp4.StatusCode, err)
	}

	if db.calls.Load() != 0 {
		t.Fatalf("denied AgentFS requests fell through to DB (%d calls), want 0", db.calls.Load())
	}
}

func TestSEC3_8_A2ACardRejectsMalformedHostAndIgnoresForwardedHost(t *testing.T) {
	app := fiber.New()
	api := app.Group("/api/v1", func(c fiber.Ctx) error {
		c.Locals("auth.principal", auth.Principal{ID: "usr_1", Kind: auth.KindHuman, Workspaces: []string{"ws_1"}})
		return c.Next()
	})
	fs := &opsFakeFactoryStore{
		factories: map[string]definition.Factory{
			"fac_1": {ID: "fac_1", WorkspaceID: "ws_1", Name: "Card Test"},
		},
	}
	RegisterFactoryA2ACardRoute(api, fs)

	// Malformed Host header must fail closed with 400.
	badReq := httptest.NewRequest(http.MethodGet, "http://aegis.local/api/v1/factories/fac_1/.well-known/agent-card.json", nil)
	badReq.Host = "evil!host"
	badResp, err := app.Test(badReq)
	if err != nil {
		t.Fatalf("malformed Host app.Test err=%v", err)
	}
	if badResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("malformed Host status=%d, want 400", badResp.StatusCode)
	}

	// X-Forwarded-Host must NOT poison the emitted A2A card URL.
	spoofReq := httptest.NewRequest(http.MethodGet, "http://aegis.internal:8443/api/v1/factories/fac_1/.well-known/agent-card.json", nil)
	spoofReq.Header.Set("X-Forwarded-Host", "attacker.evil")
	spoofResp, err := app.Test(spoofReq)
	if err != nil {
		t.Fatalf("valid Host with spoofed XFH err=%v", err)
	}
	if spoofResp.StatusCode != http.StatusOK {
		t.Fatalf("valid Host with spoofed XFH status=%d, want 200", spoofResp.StatusCode)
	}
	raw, _ := io.ReadAll(spoofResp.Body)
	if bytes.Contains(raw, []byte("attacker.evil")) || !bytes.Contains(raw, []byte("aegis.internal:8443")) {
		t.Fatalf("A2A card URL poisoned by X-Forwarded-Host: %s", string(raw))
	}
}
