package router

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/workspace"
	"github.com/gofiber/fiber/v3"
)

func setupWorkspacesApp(t *testing.T) (*fiber.App, *auth.MockProvider, *principalTestLedger) {
	t.Helper()
	SetAdminWorkspaceStore(workspace.NewMemoryStore())
	SetWorkspaceLeaseLister(nil)
	t.Cleanup(func() {
		SetAdminWorkspaceStore(nil)
		SetWorkspaceLeaseLister(nil)
	})
	idp := auth.NewMockProvider([]byte("workspaces-secret-32-bytes-long!!"), "iss", "aud")
	ledger := &principalTestLedger{}
	app := fiber.New()
	api := NewAPIGroup(app, idp, ledger)
	registerAdminConsoleDataRoutes(api, ledger)
	return app, idp, ledger
}

func doWsJSON(t *testing.T, app *fiber.App, method, path, tok string, body any) (int, map[string]any) {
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

func TestWorkspacesCRUDArchiveLeasesAndAudit(t *testing.T) {
	app, idp, ledger := setupWorkspacesApp(t)
	tokAdmin, _ := idp.Issue(auth.Principal{
		ID: "usr_admin", Kind: auth.KindHuman, Workspaces: []string{"ws_default"},
		Flags: []string{"agent.admin.console"}, ExpiresAt: time.Now().Add(time.Hour),
	})

	// Reject hyphenated ID (must match ^ws_[a-z0-9_]+$)
	st, body := doWsJSON(t, app, http.MethodPost, "/api/v1/workspaces", tokAdmin, map[string]any{
		"id": "ws-bad-hyphen", "display_name": "Bad", "llm_mode": "hybrid",
	})
	if st != http.StatusBadRequest || body["code"] != "workspace.invalid_id" {
		t.Fatalf("expected invalid_id 400, got %d %+v", st, body)
	}

	// Reject invalid llm_mode
	st, body = doWsJSON(t, app, http.MethodPost, "/api/v1/workspaces", tokAdmin, map[string]any{
		"id": "ws_good", "display_name": "Good", "llm_mode": "invalid",
	})
	if st != http.StatusBadRequest || body["code"] != "workspace.invalid_llm_mode" {
		t.Fatalf("expected invalid_llm_mode 400, got %d %+v", st, body)
	}

	// Create valid workspace
	st, created := doWsJSON(t, app, http.MethodPost, "/api/v1/workspaces", tokAdmin, map[string]any{
		"id": "ws_super_app", "display_name": "Super App", "datasource_id": "pg-main", "llm_mode": "sovereign", "description": "Core",
	})
	if st != http.StatusCreated || created["llm_mode"] != "sovereign" {
		t.Fatalf("create = %d %+v", st, created)
	}

	// Duplicate returns 409
	st, body = doWsJSON(t, app, http.MethodPost, "/api/v1/workspaces", tokAdmin, map[string]any{
		"id": "ws_super_app", "display_name": "Dup", "llm_mode": "cloud",
	})
	if st != http.StatusConflict || body["code"] != "workspace.exists" {
		t.Fatalf("expected 409 workspace.exists, got %d %+v", st, body)
	}

	// Patch updates fields
	st, updated := doWsJSON(t, app, http.MethodPatch, "/api/v1/workspaces/ws_super_app", tokAdmin, map[string]any{
		"display_name": "Super App v2", "llm_mode": "hybrid",
	})
	if st != http.StatusOK || updated["display_name"] != "Super App v2" || updated["llm_mode"] != "hybrid" {
		t.Fatalf("patch = %d %+v", st, updated)
	}

	// Archive / Unarchive
	st, arch := doWsJSON(t, app, http.MethodPost, "/api/v1/workspaces/ws_super_app/archive", tokAdmin, nil)
	if st != http.StatusOK || arch["archived"] != true {
		t.Fatalf("archive = %d %+v", st, arch)
	}
	st, unarch := doWsJSON(t, app, http.MethodPost, "/api/v1/workspaces/ws_super_app/unarchive", tokAdmin, nil)
	if st != http.StatusOK || unarch["archived"] != false {
		t.Fatalf("unarchive = %d %+v", st, unarch)
	}

	// Leases read-only unwired + live hook
	st, leases := doWsJSON(t, app, http.MethodGet, "/api/v1/workspaces/ws_super_app/leases", tokAdmin, nil)
	if st != http.StatusOK || leases["source"] != "unwired" {
		t.Fatalf("leases unwired = %d %+v", st, leases)
	}
	SetWorkspaceLeaseLister(func(_ context.Context, wsID string) ([]LeaseRecord, error) {
		return []LeaseRecord{{Resource: "repo/main.go", Holder: "node_claude_01", ExpiresAt: time.Now().Add(time.Minute)}}, nil
	})
	st, leases = doWsJSON(t, app, http.MethodGet, "/api/v1/workspaces/ws_super_app/leases", tokAdmin, nil)
	if st != http.StatusOK || leases["source"] != "live" || len(leases["items"].([]any)) != 1 {
		t.Fatalf("leases live = %d %+v", st, leases)
	}

	for _, act := range []string{"workspace.register", "workspace.update", "workspace.archive", "workspace.unarchive"} {
		if !ledger.hasAction(act) {
			t.Fatalf("missing audit action %q", act)
		}
	}
}
