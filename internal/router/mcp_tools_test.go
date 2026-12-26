package router

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"testing"

	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/cluster"
	"github.com/aegis/aegis/internal/knowledge"
	"github.com/gofiber/fiber/v3"
)

// S11 — decisions that belong to humans must not exist on the MCP surface:
// a tool left out of tools/list can still be called by name.
func TestF6MCPRegistryHasNoHumanOnlyTools(t *testing.T) {
	r := NewF6MCPRegistry(RunTools{Service: &RunService{Runs: cluster.NewRunStateStore()}})
	ctx := auth.WithPrincipal(t.Context(), auth.Principal{ID: "usr_a", Workspaces: []string{"ws_x"}})
	for _, name := range []string{"aegis_approve", "aegis_delegate", "aegis_suspend"} {
		if _, err := r.Dispatch(ctx, name, json.RawMessage(`{}`)); err == nil || !strings.Contains(err.Error(), "unknown tool") {
			t.Errorf("S11: %s can be called: err=%v", name, err)
		}
	}
	if h := r.HiddenNames(); len(h) != 0 {
		t.Errorf("hidden tools: %v", h)
	}
}

func TestF6MCPToolsListHas5Visible(t *testing.T) {
	r := NewF6MCPRegistry(RunTools{Service: &RunService{Runs: cluster.NewRunStateStore(), Queue: &mcpQueue{}, Knowledge: knowledge.Noop{}}})
	got := r.ToolsList()
	if len(got) != 5 {
		t.Errorf("visible: got %d want 5", len(got))
	}
	// Spot-check the visible 5.
	expected := []string{"aegis_dispatch", "aegis_await", "aegis_cancel", "aegis_get_run", "aegis_list_runs"}
	got_names := make([]string, 0, len(got))
	for _, t := range got {
		got_names = append(got_names, t.Name)
	}
	sort.Strings(got_names)
	for _, n := range expected {
		found := false
		for _, g := range got_names {
			if g == n {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("missing visible tool %q in %v", n, got_names)
		}
	}
}

func TestF6MCPDispatchUnknown(t *testing.T) {
	r := NewF6MCPRegistry(RunTools{Service: &RunService{Runs: cluster.NewRunStateStore(), Queue: &mcpQueue{}, Knowledge: knowledge.Noop{}}})
	_, err := r.Dispatch(t.Context(), "nope", nil)
	if err == nil || !strings.Contains(err.Error(), "unknown tool") {
		t.Errorf("got %v want unknown tool error", err)
	}
}

func TestF6MCPToolRoutesMount(t *testing.T) {
	app := fiber.New()
	r := NewF6MCPRegistry(RunTools{Service: &RunService{Runs: cluster.NewRunStateStore(), Queue: &mcpQueue{}, Knowledge: knowledge.Noop{}}})
	idp := auth.NewMockProvider([]byte("test-secret-key-32-bytes-long!!"), "test-issuer", "aegis-test")
	RegisterMCPToolRoutes(app, idp, r)

	// R1: the MCP tool surface is authenticated (P1 fix) - no token => 401.
	reqAuth := httptest.NewRequest(http.MethodGet, "/mcp/tools", nil)
	respAuth, err := app.Test(reqAuth)
	if err != nil {
		t.Fatalf("unauth get: %v", err)
	}
	respAuth.Body.Close()
	if respAuth.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated GET /mcp/tools must be 401 (R1), got %d", respAuth.StatusCode)
	}

	// POST without a token is also refused (R1).
	reqAuth2 := httptest.NewRequest(http.MethodPost, "/mcp/tools/aegis_dispatch", bytes.NewReader([]byte(`{}`)))
	respAuth2, err := app.Test(reqAuth2)
	if err != nil {
		t.Fatalf("unauth post: %v", err)
	}
	respAuth2.Body.Close()
	if respAuth2.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated POST /mcp/tools/:name must be 401 (R1), got %d", respAuth2.StatusCode)
	}

	tok, err := idp.Issue(auth.Principal{ID: "usr_test", Kind: auth.KindHuman, Workspaces: []string{"ws_x"}})
	if err != nil {
		t.Fatalf("issue token: %v", err)
	}

	// GET /mcp/tools with a valid bearer
	req := httptest.NewRequest(http.MethodGet, "/mcp/tools", nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 {
		t.Fatalf("status %d body %s", resp.StatusCode, b)
	}
	if !strings.Contains(string(b), "aegis_dispatch") {
		t.Errorf("schema missing aegis_dispatch: %s", b)
	}
	if strings.Contains(string(b), "aegis_approve") {
		t.Errorf("S11: schema leaked aegis_approve: %s", b)
	}

	// POST /mcp/tools/aegis_dispatch with a valid bearer
	body := bytes.NewReader([]byte(`{"prompt":"hi"}`))
	req2 := httptest.NewRequest(http.MethodPost, "/mcp/tools/aegis_dispatch", body)
	req2.Header.Set("Content-Type", "application/json")
	req2.Header.Set("Authorization", "Bearer "+tok)
	resp2, err := app.Test(req2)
	if err != nil {
		t.Fatalf("post: %v", err)
	}
	defer resp2.Body.Close()
	b2, _ := io.ReadAll(resp2.Body)
	if resp2.StatusCode != 200 {
		t.Fatalf("post status %d body %s", resp2.StatusCode, b2)
	}
	if !strings.Contains(string(b2), "<aegis-untrusted-output>") {
		t.Errorf("agent response missing S8 wrapper: %s", b2)
	}
}
