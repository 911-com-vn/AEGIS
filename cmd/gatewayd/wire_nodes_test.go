package main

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
	"github.com/aegis/aegis/internal/cluster"
	"github.com/gofiber/fiber/v3"
)

type nodeTestLedger struct {
	audit.NoopLedger
	mu      sync.Mutex
	actions []string
}

func (l *nodeTestLedger) Append(_ context.Context, ev audit.Event) (int64, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.actions = append(l.actions, ev.Action)
	return int64(len(l.actions)), nil
}

func TestNodeAdminRoutesListStandbyActiveOffline(t *testing.T) {
	app := fiber.New()
	idp := auth.NewMockProvider([]byte("nodes-secret-32-bytes-long-test!"), "iss", "aud")
	reg := cluster.NewRegistry()
	now := time.Now().UTC()
	reg.Upsert(cluster.NodeStatus{
		NodeID:        "node_b",
		Online:        true,
		Active:        true,
		ActiveLoad:    2,
		LastHeartbeat: now,
		Labels:        []string{"engine:codex", "docker"},
		Workspaces:    []string{"ws_default"},
	})
	reg.Upsert(cluster.NodeStatus{
		NodeID:        "node_a",
		Online:        true,
		Active:        false,
		LastHeartbeat: now,
	})
	ledger := &nodeTestLedger{}
	registerNodeAdminRoutes(app, idp, reg, ledger)

	tokAdmin, _ := idp.Issue(auth.Principal{
		ID: "usr_admin", Kind: auth.KindHuman, Workspaces: []string{"ws_default"},
		Flags: []string{"agent.admin.console"}, ExpiresAt: time.Now().Add(time.Hour),
	})

	do := func(method, path string, body any) (int, map[string]any) {
		var buf bytes.Buffer
		if body != nil {
			_ = json.NewEncoder(&buf).Encode(body)
		}
		req := httptest.NewRequest(method, path, &buf)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+tokAdmin)
		resp, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		var out map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&out)
		return resp.StatusCode, out
	}

	st, list := do(http.MethodGet, "/api/v1/nodes", nil)
	if st != http.StatusOK {
		t.Fatalf("list status = %d", st)
	}
	items := list["items"].([]any)
	if len(items) != 2 || items[0].(map[string]any)["id"] != "node_a" {
		t.Fatalf("expected sorted [node_a, node_b], got %+v", items)
	}

	st, _ = do(http.MethodPost, "/api/v1/nodes/missing/active", map[string]any{"active": false})
	if st != http.StatusNotFound {
		t.Fatalf("expected 404 for missing node, got %d", st)
	}

	st, updated := do(http.MethodPost, "/api/v1/nodes/node_b/active", map[string]any{"active": false})
	if st != http.StatusOK || updated["status"] != "standby" {
		t.Fatalf("expected standby, got %d %+v", st, updated)
	}

	st, updated = do(http.MethodPost, "/api/v1/nodes/node_b/active", map[string]any{"active": true})
	if st != http.StatusOK || updated["status"] != "active" {
		t.Fatalf("expected active, got %d %+v", st, updated)
	}

	st, updated = do(http.MethodPost, "/api/v1/nodes/node_b/offline", nil)
	if st != http.StatusOK || updated["status"] != "offline" || updated["online"] != false {
		t.Fatalf("expected offline, got %d %+v", st, updated)
	}

	if len(ledger.actions) != 3 || ledger.actions[0] != "node.set_standby" || ledger.actions[1] != "node.set_active" || ledger.actions[2] != "node.set_offline" {
		t.Fatalf("unexpected audit actions: %+v", ledger.actions)
	}
}
