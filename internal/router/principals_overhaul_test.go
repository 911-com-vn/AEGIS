package router

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/capability"
	"github.com/aegis/aegis/internal/identity"
	"github.com/gofiber/fiber/v3"
)

type principalTestLedger struct {
	audit.NoopLedger
	mu     sync.Mutex
	events []audit.Event
}

func (l *principalTestLedger) Append(_ context.Context, e audit.Event) (int64, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.events = append(l.events, e)
	return int64(len(l.events)), nil
}

func (l *principalTestLedger) hasAction(action string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, e := range l.events {
		if e.Action == action {
			return true
		}
	}
	return false
}

func setupPrincipalsApp(t *testing.T) (*fiber.App, *auth.MockProvider, *principalTestLedger) {
	t.Helper()
	SetAdminPrincipalStore(identity.NewMemoryPrincipalStore())
	SetAdminTokenStore(capability.NewMemoryTokenStore())
	t.Cleanup(func() {
		SetPrincipalSuspended("agt_ops", false)
		SetPrincipalSuspended("usr_admin", false)
		SetAdminPrincipalStore(nil)
		SetAdminTokenStore(nil)
	})
	idp := auth.NewMockProvider([]byte("principals-secret-32-bytes-long!!"), "iss", "aud")
	ledger := &principalTestLedger{}
	app := fiber.New()
	api := NewAPIGroup(app, idp, ledger)
	registerAdminConsoleDataRoutes(api, ledger)
	return app, idp, ledger
}

func doPrincipalsJSON(t *testing.T, app *fiber.App, method, path, tok string, body any) (int, map[string]any) {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		_ = json.NewEncoder(&buf).Encode(body)
	}
	req := httptest.NewRequest(method, path, &buf)
	req.Header.Set("Content-Type", "application/json")
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	resp, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

func TestPrincipalsCreateSuspendUnsuspendFlagsAndAudit(t *testing.T) {
	app, idp, ledger := setupPrincipalsApp(t)
	tokAdmin, _ := idp.Issue(auth.Principal{
		ID: "usr_admin", Kind: auth.KindHuman, Workspaces: []string{"ws_eng"},
		Flags: []string{"agent.admin.console"}, ExpiresAt: time.Now().Add(time.Hour),
	})

	// Invalid ID rejected
	st, body := doPrincipalsJSON(t, app, http.MethodPost, "/api/v1/principals", tokAdmin, map[string]any{
		"id": "bad_id", "kind": "agent", "display_name": "Bad",
	})
	if st != http.StatusBadRequest || body["code"] != "principal.invalid_id" {
		t.Fatalf("expected invalid_id 400, got %d %+v", st, body)
	}

	// Create valid agent principal
	st, created := doPrincipalsJSON(t, app, http.MethodPost, "/api/v1/principals", tokAdmin, map[string]any{
		"id": "agt_ops", "kind": "agent", "display_name": "Ops Agent",
		"dept_id": "dpt_ops", "workspaces": []string{"ws_eng"}, "flags": []string{"agent.profile.business_ops"},
	})
	if st != http.StatusCreated || created["id"] != "agt_ops" {
		t.Fatalf("create = %d %+v", st, created)
	}

	// Self-suspend rejected
	st, body = doPrincipalsJSON(t, app, http.MethodPost, "/api/v1/principals/usr_admin/suspend", tokAdmin, map[string]any{
		"reason": "oops",
	})
	if st != http.StatusConflict || body["code"] != "principal.self_suspend" {
		t.Fatalf("expected self_suspend 409, got %d %+v", st, body)
	}

	// Suspend + unsuspend agt_ops
	st, susp := doPrincipalsJSON(t, app, http.MethodPost, "/api/v1/principals/agt_ops/suspend", tokAdmin, map[string]any{
		"reason": "incident #42",
	})
	if st != http.StatusOK || susp["suspended"] != true || susp["suspended_reason"] != "incident #42" {
		t.Fatalf("suspend = %d %+v", st, susp)
	}
	if !IsPrincipalSuspended("agt_ops") {
		t.Fatal("expected IsPrincipalSuspended(agt_ops) == true")
	}

	st, unsusp := doPrincipalsJSON(t, app, http.MethodPost, "/api/v1/principals/agt_ops/unsuspend", tokAdmin, map[string]any{
		"reason": "resolved",
	})
	if st != http.StatusOK || unsusp["suspended"] != false {
		t.Fatalf("unsuspend = %d %+v", st, unsusp)
	}
	if IsPrincipalSuspended("agt_ops") {
		t.Fatal("expected IsPrincipalSuspended(agt_ops) == false")
	}

	// Grant & revoke flag + audit check
	st, _ = doPrincipalsJSON(t, app, http.MethodPost, "/api/v1/principals/agt_ops/flags", tokAdmin, map[string]any{
		"flag": "agent.tools.code_write",
	})
	if st != http.StatusOK {
		t.Fatalf("grant flag = %d", st)
	}
	st, _ = doPrincipalsJSON(t, app, http.MethodDelete, "/api/v1/principals/agt_ops/flags/agent.tools.code_write", tokAdmin, nil)
	if st != http.StatusOK {
		t.Fatalf("revoke flag = %d", st)
	}

	// Self revoke agent.admin.console requires ?confirm=1
	st, body = doPrincipalsJSON(t, app, http.MethodDelete, "/api/v1/principals/usr_admin/flags/agent.admin.console", tokAdmin, nil)
	if st != http.StatusConflict || body["code"] != "principal.self_admin_revoke" {
		t.Fatalf("expected self_admin_revoke 409, got %d %+v", st, body)
	}

	for _, act := range []string{"principal.create", "principal.suspend", "principal.unsuspend", "principal.flag.grant", "principal.flag.revoke"} {
		if !ledger.hasAction(act) {
			t.Fatalf("missing audit action %q", act)
		}
	}
}

func TestCapabilityTokenDelegateAttenuateAndRevoke(t *testing.T) {
	app, idp, ledger := setupPrincipalsApp(t)
	tokHuman, _ := idp.Issue(auth.Principal{
		ID: "usr_admin", Kind: auth.KindHuman, Workspaces: []string{"ws_eng"},
		Flags: []string{"agent.admin.console"}, ExpiresAt: time.Now().Add(time.Hour),
	})
	tokAgent, _ := idp.Issue(auth.Principal{
		ID: "agt_parent", Kind: auth.KindAgent, Workspaces: []string{"ws_eng"},
		Flags: []string{"agent.admin.console"}, ExpiresAt: time.Now().Add(time.Hour),
	})

	// Agent cannot delegate via REST
	st, body := doPrincipalsJSON(t, app, http.MethodPost, "/api/v1/principals/agt_ops/delegate", tokAgent, map[string]any{
		"workspace_id": "ws_eng", "scope": []string{"runs:read"}, "risk_class": "read",
	})
	if st != http.StatusForbidden || body["code"] != "delegation.agent_forbidden" {
		t.Fatalf("expected agent forbidden 403, got %d %+v", st, body)
	}

	// Forbidden approve scope on agent token
	st, body = doPrincipalsJSON(t, app, http.MethodPost, "/api/v1/principals/agt_ops/delegate", tokHuman, map[string]any{
		"workspace_id": "ws_eng", "scope": []string{"approval:approve"}, "risk_class": "write.local",
	})
	if st != http.StatusForbidden || body["code"] != "delegation.forbidden_scope" {
		t.Fatalf("expected forbidden_scope 403, got %d %+v", st, body)
	}

	// Issue parent token
	st, issued := doPrincipalsJSON(t, app, http.MethodPost, "/api/v1/principals/agt_ops/delegate", tokHuman, map[string]any{
		"workspace_id": "ws_eng",
		"scope":        []string{"runs:read", "runs:dispatch"},
		"risk_class":   "write.local",
		"ttl_seconds":  3600,
		"max_depth":    2,
	})
	if st != http.StatusCreated || issued["token"] == "" {
		t.Fatalf("delegate parent = %d %+v", st, issued)
	}
	parentRec := issued["record"].(map[string]any)
	parentID := parentRec["token_id"].(string)

	// Attenuation fails if scope widens
	st, body = doPrincipalsJSON(t, app, http.MethodPost, "/api/v1/principals/agt_ops/delegate", tokHuman, map[string]any{
		"workspace_id":    "ws_eng",
		"scope":           []string{"runs:read", "secrets:read"},
		"risk_class":      "write.local",
		"ttl_seconds":     1800,
		"max_depth":       2,
		"parent_token_id": parentID,
	})
	if st != http.StatusUnprocessableEntity || body["code"] != "delegation.attenuation_failed" {
		t.Fatalf("expected attenuation_failed 422, got %d %+v", st, body)
	}

	// Revoke parent token
	st, rev := doPrincipalsJSON(t, app, http.MethodDelete, "/api/v1/principals/agt_ops/tokens/"+parentID, tokHuman, nil)
	if st != http.StatusOK || rev["revoked"] != true {
		t.Fatalf("revoke = %d %+v", st, rev)
	}
	if !ledger.hasAction("capability.issue") || !ledger.hasAction("capability.revoke") {
		t.Fatal("missing capability audit events")
	}
}
