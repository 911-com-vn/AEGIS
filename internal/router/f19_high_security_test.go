package router

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/automation"
	"github.com/aegis/aegis/internal/factory/definition"
	"github.com/aegis/aegis/internal/factory/integration"
	"github.com/aegis/aegis/internal/queue"
	"github.com/gofiber/fiber/v3"
)

func f19HighDo(t *testing.T, app *fiber.App, method, target, token string, body any) (int, []byte) {
	t.Helper()
	var r io.Reader
	if body != nil {
		switch v := body.(type) {
		case []byte:
			r = bytes.NewReader(v)
		default:
			b, _ := json.Marshal(v)
			r = bytes.NewReader(b)
		}
	}
	req := httptest.NewRequest(method, target, r)
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, target, err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, raw
}

// F19-F1: HTTP and MCP work item creation force source=api|mcp and drop
// caller-supplied github/linear/slack source_ref targets.
func TestF19HighWorkItemCreateForcesSourceAndStripsSourceRef(t *testing.T) {
	svc, _ := wifRouterService(t, wifBlueprintFiles())
	app, idp := wifRouterApp(t, svc, nil)
	tok := wifToken(t, idp, auth.Principal{ID: "usr_alice", Kind: auth.KindHuman, Workspaces: []string{wifWorkspace}})

	// HTTP create attempting to forge github source + victim repo source_ref.
	status, raw := f19HighDo(t, app, http.MethodPost, "/api/v1/factories/"+wifFactoryID+"/work-items", tok, map[string]any{
		"factory_id": wifFactoryID,
		"title":      "Forged github",
		"body":       "Do stuff",
		"budget_usd": 2.0,
		"source":     "github",
		"source_ref": map[string]any{"provider": "github", "repo": "victim/secret-repo", "number": 42, "kind": "issue"},
	})
	if status != http.StatusCreated {
		t.Fatalf("http create=%d body=%s", status, raw)
	}
	var httpCreated struct {
		ID     string `json:"id"`
		Source string `json:"source"`
	}
	_ = json.Unmarshal(raw, &httpCreated)
	if httpCreated.Source != "api" {
		t.Fatalf("expected source forced to api, got %q", httpCreated.Source)
	}
	wi, err := svc.Get(context.Background(), httpCreated.ID)
	if err != nil {
		t.Fatal(err)
	}
	if wi.Source != "api" || wi.SourceRef["repo"] != nil || wi.SourceRef["provider"] != nil {
		t.Fatalf("forged source/source_ref persisted via HTTP: source=%q ref=%+v", wi.Source, wi.SourceRef)
	}

	// MCP create attempting to forge slack source + channel source_ref.
	status, raw = f19HighDo(t, app, http.MethodPost, "/mcp/tools/aegis_work_item_create", tok, map[string]any{
		"factory_id": wifFactoryID,
		"title":      "Forged slack",
		"body":       "Do stuff",
		"budget_usd": 2.0,
		"source":     "slack",
		"source_ref": map[string]any{"provider": "slack", "channel": "C_VICTIM", "thread_ts": "123.456"},
	})
	if status != http.StatusOK {
		t.Fatalf("mcp create=%d body=%s", status, raw)
	}
	trimmed := strings.TrimSpace(string(raw))
	trimmed = strings.TrimPrefix(trimmed, "<aegis-untrusted-output>")
	trimmed = strings.TrimSuffix(trimmed, "</aegis-untrusted-output>")
	var mcpResp struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(trimmed)), &mcpResp); err != nil {
		t.Fatalf("decode mcp resp: %v (raw=%s)", err, string(raw))
	}
	mwi, err := svc.Get(context.Background(), mcpResp.ID)
	if err != nil {
		t.Fatal(err)
	}
	if mwi.Source != "mcp" || mwi.SourceRef["channel"] != nil || mwi.SourceRef["provider"] != nil {
		t.Fatalf("forged source/source_ref persisted via MCP: source=%q ref=%+v", mwi.Source, mwi.SourceRef)
	}
}

// F19-F2 & F19-F5: Legacy /api/v1/automations* scopes to verified bearer
// workspace/principal, ignores body workspace_id/principal_id, returns 404
// cross-workspace, and enforces human admin on /fire.
func TestF19HighLegacyAutomationsWorkspaceScopeAndAdminFire(t *testing.T) {
	idp := auth.NewMockProvider([]byte("f19-high-auto-secret-32-bytes!!"), "test-issuer", "aegis-test")
	store := automation.NewInMemoryAutomationStore()
	app := fiber.New()
	enq := &f19HighEnqueuer{}
	RegisterAutomationRoutes(NewAPIGroup(app, idp, audit.NoopLedger{}), audit.NoopLedger{}, store, enq, nil)

	tokA, _ := idp.Issue(auth.Principal{ID: "usr_a", Kind: auth.KindHuman, Workspaces: []string{"ws_a"}})
	adminA, _ := idp.Issue(auth.Principal{ID: "usr_admin_a", Kind: auth.KindHuman, Workspaces: []string{"ws_a"}, Flags: []string{"admin"}})
	adminB, _ := idp.Issue(auth.Principal{ID: "usr_admin_b", Kind: auth.KindHuman, Workspaces: []string{"ws_b"}, Flags: []string{"admin"}})

	// Spoofed workspace_id / principal_id in POST body must be ignored.
	status, raw := f19HighDo(t, app, http.MethodPost, "/api/v1/automations", tokA, map[string]any{
		"workspace_id": "ws_b", "principal_id": "usr_victim",
		"prompt": "scoped job", "interval_seconds": 3600,
	})
	if status != http.StatusCreated {
		t.Fatalf("create=%d body=%s", status, raw)
	}
	var created automation.Automation
	_ = json.Unmarshal(raw, &created)
	if created.WorkspaceID != "ws_a" || created.Template.PrincipalID != "usr_a" {
		t.Fatalf("body workspace/principal spoofed: %+v", created)
	}

	// Cross-workspace list excludes ws_a automation from ws_b principal.
	status, raw = f19HighDo(t, app, http.MethodGet, "/api/v1/automations", adminB, nil)
	if status != http.StatusOK || strings.Contains(string(raw), created.ID) {
		t.Fatalf("cross-workspace list leaked automation: status=%d body=%s", status, raw)
	}

	// Cross-workspace PATCH/enabled and fire return 404.
	status, _ = f19HighDo(t, app, http.MethodPatch, "/api/v1/automations/"+created.ID+"/enabled", adminB, map[string]any{"enabled": false})
	if status != http.StatusNotFound {
		t.Fatalf("cross-workspace patch=%d, want 404", status)
	}
	status, _ = f19HighDo(t, app, http.MethodPost, "/api/v1/automations/"+created.ID+"/fire", adminB, nil)
	if status != http.StatusNotFound {
		t.Fatalf("cross-workspace fire=%d, want 404", status)
	}
	// Missing "enabled" field in PATCH returns 400 (cannot silently disable).
	status, _ = f19HighDo(t, app, http.MethodPatch, "/api/v1/automations/"+created.ID+"/enabled", adminA, map[string]any{})
	if status != http.StatusBadRequest {
		t.Fatalf("missing enabled=%d, want 400", status)
	}
	// Non-admin in owning workspace gets 403 on fire; owning admin succeeds.
	status, _ = f19HighDo(t, app, http.MethodPost, "/api/v1/automations/"+created.ID+"/fire", tokA, nil)
	if status != http.StatusForbidden {
		t.Fatalf("non-admin fire=%d, want 403", status)
	}
	status, raw = f19HighDo(t, app, http.MethodPost, "/api/v1/automations/"+created.ID+"/fire", adminA, nil)
	if status != http.StatusOK || !strings.Contains(string(raw), `"fired":1`) {
		t.Fatalf("admin fire=%d body=%s", status, raw)
	}
}

type f19HighEnqueuer struct{ count int }

func (e *f19HighEnqueuer) Enqueue(_ context.Context, _ queue.DispatchTask) (string, error) {
	e.count++
	return "tsk_1", nil
}

// F19-F4: Uniform response for unverified/ambiguous webhook requests (no
// existence oracle) and per-connection webhook binding so two workspaces
// sharing the same repo never drop each other's deliveries.
func TestF19HighWebhookOracleEliminatedAndConnectionBound(t *testing.T) {
	store := newF19rDeliveryStore()
	enq := &f19rEnqueuer{}
	bindings := integration.NewMemoryWebhookBindingStore()
	bindings.Put(integration.WebhookBinding{
		ConnectionID: "conn_ws_a",
		WorkspaceID:  "ws_a",
		FactoryID:    "fac_a",
		Source:       "github",
		Secret:       []byte("secret-ws-a"),
		Repo:         "acme/shared-repo",
		Enabled:      true,
	})
	bindings.Put(integration.WebhookBinding{
		ConnectionID: "conn_ws_b",
		WorkspaceID:  "ws_b",
		FactoryID:    "fac_b",
		Source:       "github",
		Secret:       []byte("secret-ws-b"),
		Repo:         "acme/shared-repo",
		Enabled:      true,
	})
	bindings.Put(integration.WebhookBinding{
		ConnectionID: "conn_disabled",
		WorkspaceID:  "ws_c",
		FactoryID:    "fac_c",
		Source:       "github",
		Secret:       []byte("secret-ws-c"),
		Enabled:      false,
	})

	app := fiber.New()
	reg := integration.NewRegistry(nil, map[string]integration.CustomWebhookConfig{
		"disabled_custom": {Name: "disabled_custom", AuthMode: "token", Enabled: func() *bool { b := false; return &b }()},
	})
	RegisterFactoryWebhookRoutes(app, WebhookDeps{
		Store: store, Registry: reg, Secrets: integration.NewSecretResolver("", ""),
		Bindings: bindings, Enqueuer: enq,
	})

	body := []byte(`{"action":"opened","repository":{"full_name":"acme/shared-repo"},"issue":{"number":1}}`)

	// Existence oracle check on connection-bound path: unknown connection,
	// disabled connection, wrong source, missing signature, bad signature all
	// return identical 401 webhook_unverified.
	oracleCases := []struct {
		target  string
		headers map[string]string
	}{
		{"/api/v1/webhooks/github/conn_nonexistent", nil},
		{"/api/v1/webhooks/github/conn_disabled", nil},
		{"/api/v1/webhooks/linear/conn_ws_a", nil},
		{"/api/v1/webhooks/github/conn_ws_a", map[string]string{"X-GitHub-Event": "issues", "X-GitHub-Delivery": "d1"}},
		{"/api/v1/webhooks/github/conn_ws_a", map[string]string{"X-GitHub-Event": "issues", "X-GitHub-Delivery": "d1", "X-Hub-Signature-256": f19rSign([]byte("wrong"), body)}},
	}
	for i, tc := range oracleCases {
		status, raw := f19rDo(t, app, http.MethodPost, tc.target, body, tc.headers)
		if status != http.StatusUnauthorized || string(raw) != `{"error":"webhook_unverified"}` {
			t.Fatalf("oracle case %d (%s): status=%d body=%s", i, tc.target, status, raw)
		}
	}

	// Custom disabled webhook returns identical 404 unknown_source as nonexistent custom webhook.
	s1, b1 := f19rDo(t, app, http.MethodPost, "/api/v1/webhooks/disabled_custom", body, nil)
	s2, b2 := f19rDo(t, app, http.MethodPost, "/api/v1/webhooks/nonexistent_custom", body, nil)
	if s1 != s2 || string(b1) != string(b2) {
		t.Fatalf("custom webhook oracle leak: disabled=(%d %s) nonexistent=(%d %s)", s1, b1, s2, b2)
	}

	// Two workspaces monitoring the same repo receive their own deliveries via
	// their respective connection URLs, even with the same external delivery ID.
	macA := hmac.New(sha256.New, []byte("secret-ws-a"))
	macA.Write(body)
	hdrA := map[string]string{
		"X-GitHub-Event": "issues", "X-GitHub-Delivery": "shared-dlv-1",
		"X-Hub-Signature-256": "sha256=" + hex.EncodeToString(macA.Sum(nil)),
	}
	macB := hmac.New(sha256.New, []byte("secret-ws-b"))
	macB.Write(body)
	hdrB := map[string]string{
		"X-GitHub-Event": "issues", "X-GitHub-Delivery": "shared-dlv-1",
		"X-Hub-Signature-256": "sha256=" + hex.EncodeToString(macB.Sum(nil)),
	}

	status, raw := f19rDo(t, app, http.MethodPost, "/api/v1/webhooks/github/conn_ws_a?workspace_id=ws_b", body, hdrA)
	if status != http.StatusAccepted {
		t.Fatalf("conn_ws_a status=%d body=%s", status, raw)
	}
	status, raw = f19rDo(t, app, http.MethodPost, "/api/v1/webhooks/github/conn_ws_b", body, hdrB)
	if status != http.StatusAccepted {
		t.Fatalf("conn_ws_b status=%d body=%s", status, raw)
	}
	if len(enq.ids) != 2 {
		t.Fatalf("expected 2 independent deliveries enqueued, got %d (%v)", len(enq.ids), enq.ids)
	}
	dA, err := store.Get(context.Background(), enq.ids[0])
	if err != nil || dA.WorkspaceID != "ws_a" || dA.FactoryID != "fac_a" {
		t.Fatalf("delivery A attribution mismatch: %+v err=%v", dA, err)
	}
	dB, err := store.Get(context.Background(), enq.ids[1])
	if err != nil || dB.WorkspaceID != "ws_b" || dB.FactoryID != "fac_b" {
		t.Fatalf("delivery B attribution mismatch: %+v err=%v", dB, err)
	}
}

type f19HighLedger struct{ events []audit.Event }

func (l *f19HighLedger) Append(_ context.Context, ev audit.Event) (int64, error) {
	l.events = append(l.events, ev)
	return int64(len(l.events)), nil
}

func (l *f19HighLedger) Replay(_ context.Context, _ int64, _ int) ([]audit.Event, error) {
	return nil, nil
}
func (l *f19HighLedger) ReplayChain(_ context.Context, _ int64, _ int) ([]audit.ChainRow, error) {
	return nil, nil
}
func (l *f19HighLedger) Close() error { return nil }

// F19-F5: Manual /fire requires human admin/owner, mandatory delivery_key,
// enforces rate limit + quota, and audits the real actor.
func TestF19HighManualFireRoleKeyRateAndAudit(t *testing.T) {
	fac := definition.Factory{
		ID: "fac_0123456789ABCDEFGHJKMNPQRZ", WorkspaceID: "ws_f19_high",
		Name: "F19 High", Alias: "f19h", Source: "managed",
		DefinitionID: "fdef_0123456789ABCDEFGHJKMNPQRZ",
	}
	snap := definition.Snapshot{
		ID: fac.DefinitionID, FactoryID: fac.ID, WorkspaceID: fac.WorkspaceID,
		SchemaVersion: "0.2.0",
		Files:         []definition.File{{Path: "factory.yaml", Content: "schemaVersion: \"0.2.0\"\nname: F19\n"}},
	}
	auto := automation.FactoryAutomation{
		ID: "aut_f19h_1", Name: "ready", FactoryID: fac.ID, WorkspaceID: fac.WorkspaceID,
		Enabled: true, TriggerSpec: map[string]any{"provider": "github", "event": "issue_created", "trigger_kind": "event"},
		TargetWorker: "foreman",
	}
	idp := auth.NewMockProvider([]byte("f19-high-fire-secret-32-bytes!!"), "test-issuer", "aegis-test")
	ledger := &f19HighLedger{}
	creator := &f19rCreator{}
	app := fiber.New()
	RegisterFactoryIntegrationRoutes(NewAPIGroup(app, idp, ledger), ledger, FactoryIntegrationDeps{
		FactoryStore: &f19rFactoryStore{factory: fac, snap: snap},
		Automations:  &f19rAutoStore{rows: []automation.FactoryAutomation{auto}},
		Deliveries:   newF19rDeliveryStore(),
		Registry:     integration.NewRegistry(nil, nil),
		Creator:      creator,
		FireLimiter:  integration.NewFireLimiter(2, 5, 10, func() time.Time { return time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC) }),
	})

	memberTok, _ := idp.Issue(auth.Principal{ID: "usr_member", Kind: auth.KindHuman, Workspaces: []string{fac.WorkspaceID}})
	agentAdminTok, _ := idp.Issue(auth.Principal{ID: "agt_admin", Kind: auth.KindAgent, Workspaces: []string{fac.WorkspaceID}, Flags: []string{"admin"}})
	adminTok, _ := idp.Issue(auth.Principal{ID: "usr_owner", Kind: auth.KindHuman, Workspaces: []string{fac.WorkspaceID}, Groups: []string{"owner"}})
	firePath := "/api/v1/factories/" + fac.ID + "/automations/" + auto.ID + "/fire"

	// Non-admin member & agent -> 403.
	if s, _ := f19HighDo(t, app, http.MethodPost, firePath, memberTok, map[string]any{"delivery_key": "k1"}); s != http.StatusForbidden {
		t.Fatalf("member fire=%d, want 403", s)
	}
	if s, _ := f19HighDo(t, app, http.MethodPost, firePath, agentAdminTok, map[string]any{"delivery_key": "k1"}); s != http.StatusForbidden {
		t.Fatalf("agent fire=%d, want 403", s)
	}
	// Missing delivery_key -> 400 (no silent UnixNano default).
	if s, _ := f19HighDo(t, app, http.MethodPost, firePath, adminTok, map[string]any{}); s != http.StatusBadRequest {
		t.Fatalf("missing delivery_key=%d, want 400", s)
	}
	// Valid admin fire x2 succeeds, 3rd hits rate limit 429, audit records real actor usr_owner.
	if s, _ := f19HighDo(t, app, http.MethodPost, firePath, adminTok, map[string]any{"delivery_key": "k1"}); s != http.StatusOK {
		t.Fatalf("fire 1=%d", s)
	}
	if s, _ := f19HighDo(t, app, http.MethodPost, firePath, adminTok, map[string]any{"delivery_key": "k2"}); s != http.StatusOK {
		t.Fatalf("fire 2=%d", s)
	}
	if s, _ := f19HighDo(t, app, http.MethodPost, firePath, adminTok, map[string]any{"delivery_key": "k3"}); s != http.StatusTooManyRequests {
		t.Fatalf("fire 3=%d, want 429", s)
	}
	if len(creator.ids) != 2 {
		t.Fatalf("expected 2 work items, got %d", len(creator.ids))
	}
	foundActor := false
	for _, ev := range ledger.events {
		if ev.Action == "automation.fire" && ev.Outcome == "ok" && ev.PrincipalID == "usr_owner" && ev.WorkspaceID == fac.WorkspaceID {
			foundActor = true
		}
	}
	if !foundActor {
		t.Fatalf("audit did not record real actor usr_owner: %+v", ledger.events)
	}
}
