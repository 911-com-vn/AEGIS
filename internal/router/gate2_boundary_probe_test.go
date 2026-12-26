package router

import (
	"context"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/capability"
	"github.com/gofiber/fiber/v3"
)

type spyCancelClient struct {
	mu       sync.Mutex
	messages []struct {
		subject string
		payload string
	}
}

func (s *spyCancelClient) Publish(subject string, payload []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.messages = append(s.messages, struct {
		subject string
		payload string
	}{subject: subject, payload: string(payload)})
	return nil
}

func TestGate2RetentionPresenceNotificationsNegativeBoundaries(t *testing.T) {
	app, tok := setupMilestone1TestApp(t, nil)

	// 1. Retention policies: ttl_hours <= 0 and unknown/SQLi table_name -> 400
	badRetentionPayloads := []string{
		`{"table_name":"webhook_call_history","ttl_hours":0}`,
		`{"table_name":"webhook_call_history","ttl_hours":-24}`,
		`{"table_name":"users; DROP TABLE retention_policies;--","ttl_hours":24}`,
		`{"table_name":"nonexistent_table","ttl_hours":24}`,
		`{"table_name":"","ttl_hours":24}`,
	}
	for _, body := range badRetentionPayloads {
		resp := doJSON(t, app, http.MethodPut, "/api/v1/system/retention/policies", tok, body)
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("retention PUT %s: expected 400, got %d", body, resp.StatusCode)
		}
	}

	// 2. Agent notifications: invalid levels -> 400
	for _, lvl := range []string{"errors", "none", "bogus", ""} {
		resp := doJSON(t, app, http.MethodPut, "/api/v1/agents/agt_probe/notifications", tok, `{"level":"`+lvl+`"}`)
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("notifications PUT level=%q: expected 400, got %d", lvl, resp.StatusCode)
		}
	}

	// 3. Operator presence: invalid state -> 400
	for _, st := range []string{"busy", "invisible", "online; DROP TABLE operator_presence_sessions", ""} {
		resp := doJSON(t, app, http.MethodPut, "/api/v1/system/presence", tok, `{"state":"`+st+`"}`)
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("presence PUT state=%q: expected 400, got %d", st, resp.StatusCode)
		}
	}
}

func TestGate2OAuthRelayHTTPExpiry410AndSingleUseReplay(t *testing.T) {
	app := fiber.New()
	idp := auth.NewMockProvider([]byte("test-secret-key-32-bytes-long!!"), "iss", "aud")
	broker := NewOAuthRelayBroker(40 * time.Millisecond)
	RegisterOAuthRelayRoutes(app, idp, broker)

	tok, err := idp.IssueWithFlags(auth.Principal{
		ID: "usr_admin", Kind: auth.KindHuman, Workspaces: []string{"ws_1"},
	}, []string{"agent.admin.console"})
	if err != nil {
		t.Fatalf("issue token: %v", err)
	}

	// 1. Expired session -> 410 Gone on callback & consume
	sExp, err := broker.Create("node_1", "github", time.Now())
	if err != nil {
		t.Fatalf("create expired session: %v", err)
	}
	time.Sleep(65 * time.Millisecond)

	cbExp := doJSON(t, app, http.MethodGet, "/oauth/relay/callback?state="+sExp.State+"&code=c1", "", "")
	if cbExp.StatusCode != http.StatusGone {
		t.Fatalf("expired callback: expected 410, got %d", cbExp.StatusCode)
	}

	sExp2, err := broker.Create("node_1", "github", time.Now())
	if err != nil {
		t.Fatalf("create expired session 2: %v", err)
	}
	time.Sleep(65 * time.Millisecond)
	conExp := doJSON(t, app, http.MethodGet, "/api/v1/oauth/relay/"+sExp2.State, tok, "")
	if conExp.StatusCode != http.StatusGone {
		t.Fatalf("expired consume: expected 410, got %d", conExp.StatusCode)
	}

	// 2. Single-use completion & single-use consume replay rejected
	sValid, err := broker.Create("node_1", "github", time.Now())
	if err != nil {
		t.Fatalf("create valid session: %v", err)
	}
	cb1 := doJSON(t, app, http.MethodGet, "/oauth/relay/callback?state="+sValid.State+"&code=ok_code", "", "")
	if cb1.StatusCode != http.StatusOK {
		t.Fatalf("first callback: expected 200, got %d", cb1.StatusCode)
	}
	cbReplay := doJSON(t, app, http.MethodGet, "/oauth/relay/callback?state="+sValid.State+"&code=replay_code", "", "")
	if cbReplay.StatusCode != http.StatusBadRequest {
		t.Fatalf("replay callback: expected 400, got %d", cbReplay.StatusCode)
	}
	con1 := doJSON(t, app, http.MethodGet, "/api/v1/oauth/relay/"+sValid.State, tok, "")
	if con1.StatusCode != http.StatusOK {
		t.Fatalf("first consume: expected 200, got %d", con1.StatusCode)
	}
	conReplay := doJSON(t, app, http.MethodGet, "/api/v1/oauth/relay/"+sValid.State, tok, "")
	if conReplay.StatusCode != http.StatusNotFound {
		t.Fatalf("replay consume: expected 404, got %d", conReplay.StatusCode)
	}
}

func TestGate2ACPPermissionDenyDoesNotEmitRunCancel(t *testing.T) {
	prevClient := natsCancelClient
	prevReply := PermissionReplyHook
	spy := &spyCancelClient{}
	natsCancelClient = spy
	var repliedDecision string
	PermissionReplyHook = func(_ context.Context, _ capability.Approval, decision, _, _ string) error {
		repliedDecision = decision
		return nil
	}
	defer func() {
		natsCancelClient = prevClient
		PermissionReplyHook = prevReply
	}()

	app := fiber.New()
	idp := auth.NewMockProvider([]byte("test-secret-key-32-bytes-long!!"), "iss", "aud")
	api := NewAPIGroup(app, idp, audit.NoopLedger{})
	store := newStaff2MemApprovalStore()
	_ = store.Create(context.Background(), capability.Approval{
		ID:          "apr_acp_deny_1",
		RunID:       "run_acp_deny_1",
		PrincipalID: "node_1",
		WorkspaceID: "ws_1",
		Action:      "acp.permission:Bash",
		RiskClass:   capability.RiskWriteShared,
		State:       capability.ApprovalPending,
		ExpiresAt:   time.Now().Add(time.Hour),
		Payload:     map[string]any{"request_id": "perm_deny_1", "reply_subject": "aegis.v1.ws_1.run.run_acp_deny_1.permission.reply.perm_deny_1"},
	})
	RegisterApprovalRoutesWithDeps(api, store, nil, nil, nil, nil)

	tok, _ := idp.IssueWithFlags(auth.Principal{ID: "usr_admin", Kind: auth.KindHuman, Workspaces: []string{"ws_1"}}, []string{"agent.admin.console"})
	resp := doJSON(t, app, http.MethodPost, "/api/v1/approvals/apr_acp_deny_1/decision", tok, `{"decision":"deny","reason":"nope"}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("deny decision status=%d", resp.StatusCode)
	}
	if repliedDecision != "deny" {
		t.Fatalf("expected PermissionReplyHook decision=deny, got %q", repliedDecision)
	}
	spy.mu.Lock()
	defer spy.mu.Unlock()
	if len(spy.messages) != 0 {
		t.Fatalf("expected zero run.cancel NATS messages on acp.permission deny, got %+v", spy.messages)
	}
}
