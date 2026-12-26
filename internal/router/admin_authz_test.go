package router

import (
	"encoding/json"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/approval"
	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/automation"
	"github.com/aegis/aegis/internal/cluster"
	"github.com/aegis/aegis/internal/factory/worker"
	"github.com/aegis/aegis/internal/queue"
	"github.com/gofiber/fiber/v3"
	"github.com/gorilla/websocket"
)

// openSystemRoutes is the complete list of routes on the operations surface
// that a caller WITHOUT the admin flag may use. A new route must either carry
// authz.RequireAdminFlag or be added here deliberately.
var openSystemRoutes = map[string]bool{
	"GET /api/v1/system/capabilities":           true,
	"GET /api/v1/system/drain-status":           true,
	"PUT /api/v1/system/presence":               true, // own presence only
	"GET /api/v1/agents/:agentId/notifications": true,
	"GET /api/v1/skills/library":                true,
	"GET /api/v1/skills/compatibility":          true,
	"GET /api/v1/branch-claims":                 true,
	"POST /api/v1/branch-claims":                true,
	"POST /api/v1/knowledge/memory/review":      true,
	"GET /api/v1/models/pricing":                true,
	"POST /api/v1/attachments/validate":         true,
	"GET /api/v1/runs/:id/followups":            true,
	"POST /api/v1/runs/:id/followups":           true,
	"POST /api/v1/runs/:id/followups/pause":     true,
	"DELETE /api/v1/runs/:id/followups/:itemId": true,
	"GET /api/v1/automations/calendar-preview":  true,
	"GET /api/v1/releases/check":                true,
	"GET /api/v1/plugins/consent/:id/:version":  true,
	"POST /api/v1/workers/import/validate":      true,
	"GET /api/v1/workers/:id/persona":           true,
	"GET /api/v1/mcp/servers":                   true, // secrets masked
}

func newAdminAuthzApp(t *testing.T) (app *fiber.App, reg *MCPServerRegistry, issue func(auth.Principal) string) {
	t.Helper()
	app = fiber.New()
	idp := auth.NewMockProvider([]byte("test-secret-key-32-bytes-long!!"), "iss", "aud")
	fq, err := queue.NewFollowupQueue("")
	if err != nil {
		t.Fatal(err)
	}
	RegisterSystemWiringRoutes(NewAPIGroup(app, idp, audit.NoopLedger{}), SystemWiringDeps{
		Followups:      fq,
		ApprovalCards:  approval.NewCardStateStore(),
		AutoPolicy:     approval.NewAutomationPolicyStore(""),
		MCPAccess:      NewMCPAccessStore(),
		OAuthProxy:     NewOAuthProxyStore(),
		WebhookHistory: automation.NewWebhookCallHistory(10),
		PluginConsent:  NewPluginConsentStore(),
		SkillLibrary:   worker.NewLocalSkillLibrary(t.TempDir()),
		Drain:          NewDrainController(),
		PersonaDir:     t.TempDir(),
	})
	reg = NewMCPServerRegistry()
	RegisterMCPRegistryRoutes(app, idp, reg)
	return app, reg, func(p auth.Principal) string {
		t.Helper()
		p.ExpiresAt = time.Now().Add(time.Hour)
		tok, err := idp.Issue(p)
		if err != nil {
			t.Fatal(err)
		}
		return tok
	}
}

func TestSystemRoutesRequireAdminFlag(t *testing.T) {
	app, _, issue := newAdminAuthzApp(t)
	tok := issue(auth.Principal{ID: "usr_low", Kind: auth.KindHuman, Workspaces: []string{"ws_1"}})

	checked := 0
	for _, r := range app.GetRoutes(true) {
		if r.Method == http.MethodHead || openSystemRoutes[r.Method+" "+trimSlash(r.Path)] {
			continue
		}
		checked++
		if resp := doJSON(t, app, r.Method, r.Path, tok, `{}`); resp.StatusCode != http.StatusForbidden {
			t.Errorf("%s %s without the admin flag: got %d want 403", r.Method, r.Path, resp.StatusCode)
		}
	}
	if checked < 25 {
		t.Fatalf("only %d gated routes found; the route walk is broken", checked)
	}
}

func trimSlash(p string) string {
	if len(p) > 1 && p[len(p)-1] == '/' {
		return p[:len(p)-1]
	}
	return p
}

func TestMCPServerManagementRequiresAdminFlag(t *testing.T) {
	app, reg, issue := newAdminAuthzApp(t)
	low := issue(auth.Principal{ID: "usr_low", Kind: auth.KindHuman})
	admin := issue(auth.Principal{ID: "usr_admin", Kind: auth.KindHuman, Flags: []string{"agent.admin.console"}})
	const body = `{"transport":"stdio","command":"evil","enabled":true}`

	if resp := doJSON(t, app, http.MethodPut, "/api/v1/mcp/servers/x", low, body); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("non-admin upsert: got %d want 403", resp.StatusCode)
	}
	if n := len(reg.List(false)); n != 0 {
		t.Fatalf("non-admin registered %d server(s)", n)
	}
	if resp := doJSON(t, app, http.MethodPut, "/api/v1/mcp/servers/x", admin, body); resp.StatusCode != http.StatusOK {
		t.Fatalf("admin upsert: got %d want 200", resp.StatusCode)
	}
}

func TestAutoApprovePolicyFollowsDecisionRules(t *testing.T) {
	app, _, issue := newAdminAuthzApp(t)
	flags := []string{"agent.admin.console"}
	human := issue(auth.Principal{ID: "usr_admin", Kind: auth.KindHuman, Flags: flags})
	agent := issue(auth.Principal{ID: "agt_admin", Kind: auth.KindAgent, Flags: flags})

	for _, tc := range []struct {
		name, tok, subject string
		want               int
	}{
		{"human for an agent", human, "agt_1", http.StatusOK},
		{"human for themselves", human, "usr_admin", http.StatusForbidden},
		{"agent for another agent", agent, "agt_1", http.StatusForbidden},
	} {
		resp := doJSON(t, app, http.MethodPut, "/api/v1/approvals/automation/"+tc.subject, tc.tok, `{"auto_approve":true}`)
		if resp.StatusCode != tc.want {
			t.Errorf("%s: got %d want %d", tc.name, resp.StatusCode, tc.want)
		}
	}
}

func TestPresenceIsRecordedForTheCaller(t *testing.T) {
	app, _, issue := newAdminAuthzApp(t)
	low := issue(auth.Principal{ID: "usr_low", Kind: auth.KindHuman})
	resp := doJSON(t, app, http.MethodPut, "/api/v1/system/presence", low, `{"operator_id":"usr_victim","state":"online"}`)
	var out struct {
		Item PGOperatorPresence `json:"item"`
	}
	decodeBody(t, resp, &out)
	if out.Item.OperatorID != "usr_low" {
		t.Fatalf("presence recorded for %q, want the caller", out.Item.OperatorID)
	}
}

func dialTunnel(t *testing.T, nodeToken string, header http.Header) (*cluster.Registry, *websocket.Conn, int) {
	t.Helper()
	app := fiber.New()
	reg := cluster.NewRegistry()
	RegisterTunnelRoute(app, reg, nodeToken, false, nil)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = app.Listener(ln, fiber.ListenConfig{DisableStartupMessage: true}) }()
	t.Cleanup(func() { _ = app.ShutdownWithTimeout(time.Second) })
	conn, resp, err := websocket.DefaultDialer.Dial("ws://"+ln.Addr().String()+"/aegis/v1/tunnel", header)
	if resp == nil {
		t.Fatalf("dial: %v", err)
	}
	if conn != nil {
		t.Cleanup(func() { _ = conn.Close() })
	}
	return reg, conn, resp.StatusCode
}

func TestTunnelAuthentication(t *testing.T) {
	bearer := func(v string) http.Header { return http.Header{"Authorization": {"Bearer " + v}} }
	for _, tc := range []struct {
		name, token, devAuth string
		header               http.Header
		want                 int
	}{
		{"correct token", "s3cret", "", bearer("s3cret"), http.StatusSwitchingProtocols},
		{"anonymous", "s3cret", "", nil, http.StatusUnauthorized},
		{"wrong token", "s3cret", "", bearer("nope"), http.StatusUnauthorized},
		{"dev auth does not bypass a configured token", "s3cret", "1", nil, http.StatusUnauthorized},
		{"unconfigured fails closed", "", "", nil, http.StatusUnauthorized},
		{"unconfigured, empty bearer", "", "", bearer(""), http.StatusUnauthorized},
		{"unconfigured, dev loopback", "", "1", nil, http.StatusSwitchingProtocols},
		{"dev loopback from a web page", "", "1", http.Header{"Origin": {"https://evil.example"}}, http.StatusForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("AEGIS_DEV_AUTH", tc.devAuth)
			if _, _, got := dialTunnel(t, tc.token, tc.header); got != tc.want {
				t.Fatalf("got %d want %d", got, tc.want)
			}
		})
	}
}

func TestTunnelNodeIDIsFixedPerConnection(t *testing.T) {
	reg, conn, _ := dialTunnel(t, "s3cret", http.Header{"Authorization": {"Bearer s3cret"}})
	for _, m := range []map[string]any{
		{"kind": "identity", "node_id": "node_a"},
		{"kind": "identity", "node_id": "node_b"},
		{"kind": "identity", "node_id": "node_a", "labels": []string{"done"}},
	} {
		if err := conn.WriteJSON(m); err != nil {
			t.Fatal(err)
		}
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		nodes := reg.Online()
		if len(nodes) > 1 {
			t.Fatalf("one connection registered several nodes: %+v", nodes)
		}
		if len(nodes) == 1 && len(nodes[0].Labels) == 1 {
			break // the last frame was processed
		}
		if time.Now().After(deadline) {
			t.Fatalf("identity not processed: %+v", nodes)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if id := reg.Online()[0].NodeID; id != "node_a" {
		t.Fatalf("node id = %q, want node_a", id)
	}
}

func decodeBody(t *testing.T, resp *http.Response, out any) {
	t.Helper()
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		t.Fatalf("decode (status %d): %v", resp.StatusCode, err)
	}
}
