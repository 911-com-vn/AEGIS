package router

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/automation"
	"github.com/aegis/aegis/internal/capability"
	"github.com/aegis/aegis/internal/factory/integration"
	"github.com/gofiber/fiber/v3"
)

func TestMCPDiscoverySearchesLiveF6Registry(t *testing.T) {
	app := fiber.New()
	idp := auth.NewMockProvider([]byte("test-secret-key-32-bytes-long!!"), "iss", "aud")
	reg := NewF6MCPRegistry(RunTools{})
	RegisterMCPDiscoveryRoutes(app, idp, reg, audit.NoopLedger{})

	tok, err := idp.Issue(auth.Principal{
		ID: "usr_tester", Kind: auth.KindHuman, Workspaces: []string{"ws_1"},
	})
	if err != nil {
		t.Fatalf("issue token: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/mcp/discover/search", bytes.NewBufferString(`{"query":"run","limit":5}`))
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Content-Type", "application/json")
	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d", resp.StatusCode)
	}
	var out struct {
		Results []DiscoveryToolResult `json:"results"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(out.Results) == 0 {
		t.Fatalf("expected non-empty MCP discovery results from live F6 registry")
	}
}

func TestApprovalCardHookOpenAndResolve(t *testing.T) {
	prev := ApprovalCardHook
	defer func() { ApprovalCardHook = prev }()

	var events []string
	ApprovalCardHook = func(_ context.Context, a capability.Approval, state string) {
		events = append(events, a.ID+":"+state)
	}

	app := fiber.New()
	idp := auth.NewMockProvider([]byte("test-secret-key-32-bytes-long!!"), "iss", "aud")
	api := app.Group("/api/v1", auth.RequireBearerHandler(idp))
	store := newMemoryApprovalStore()
	RegisterApprovalRoutesWithDeps(api, store, nil, nil, nil, nil)

	tok, err := idp.IssueWithFlags(auth.Principal{
		ID: "usr_admin", Kind: auth.KindHuman, Workspaces: []string{"ws_1"},
	}, []string{"agent.admin.console"})
	if err != nil {
		t.Fatalf("issue token: %v", err)
	}

	agentTok, err := idp.Issue(auth.Principal{ID: "agt_1", Kind: auth.KindAgent, Workspaces: []string{"ws_1"}})
	if err != nil {
		t.Fatalf("issue agent token: %v", err)
	}

	createBody := `{"task_id":"tsk_1","run_id":"run_1","principal_id":"agt_1","workspace_id":"ws_1","action":"shell.exec","risk_class":"read"}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/approvals", bytes.NewBufferString(createBody))
	req.Header.Set("Authorization", "Bearer "+agentTok)
	req.Header.Set("Content-Type", "application/json")
	resp, err := app.Test(req)
	if err != nil || resp.StatusCode != http.StatusCreated {
		t.Fatalf("create approval failed: err=%v status=%v", err, resp)
	}
	var created capability.Approval
	_ = json.NewDecoder(resp.Body).Decode(&created)

	decReq := httptest.NewRequest(http.MethodPost, "/api/v1/approvals/"+created.ID+"/decision", bytes.NewBufferString(`{"decision":"approve","reason":"ok"}`))
	decReq.Header.Set("Authorization", "Bearer "+tok)
	decReq.Header.Set("Content-Type", "application/json")
	decResp, err := app.Test(decReq)
	if err != nil || decResp.StatusCode != http.StatusOK {
		t.Fatalf("decide approval failed: err=%v status=%v", err, decResp)
	}

	if len(events) != 2 || events[0] != created.ID+":open" || events[1] != created.ID+":resolved" {
		t.Fatalf("unexpected ApprovalCardHook events: %v", events)
	}
}

func TestWebhookRecordCallCapturesRejected(t *testing.T) {
	t.Setenv("AEGIS_GITHUB_WEBHOOK_SECRET", "test-secret-for-wiring-hook")
	hist := automation.NewWebhookCallHistory(10)
	app := fiber.New()
	reg := integration.NewRegistry(nil, nil)
	store := integration.NewMemoryDeliveryStore()
	RegisterFactoryWebhookRoutes(app, WebhookDeps{
		Store:    store,
		Registry: reg,
		Secrets:  integration.NewSecretResolver("", ""),
		Now:      func() time.Time { return time.Unix(1700000000, 0).UTC() },
		RecordCall: func(_ context.Context, rec automation.WebhookCallRecord) {
			hist.Record(rec)
		},
	})

	req := httptest.NewRequest(http.MethodPost, "/api/v1/webhooks/github", bytes.NewBufferString(`{"action":"opened"}`))
	req.Header.Set("X-GitHub-Event", "issues")
	req.Header.Set("X-GitHub-Delivery", "dlv_test_1")
	req.Header.Set("X-Hub-Signature-256", "sha256=deadbeef")
	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("webhook request failed: %v", err)
	}
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 for bad signature, got %d", resp.StatusCode)
	}
	items := hist.List("github")
	if len(items) == 0 || items[0].Outcome != "failed" || items[0].SkipReason != "signature_rejected" {
		t.Fatalf("expected failed signature_rejected webhook history record, got %+v", items)
	}
}
