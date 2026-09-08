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

	"github.com/gofiber/fiber/v3"
)

// S11 — visible tools must NOT include the 3 hidden names.
func TestF6MCPRegistryExcludesHidden(t *testing.T) {
	r := NewF6MCPRegistry()
	forbidden := []string{"aegis_approve", "aegis_delegate", "aegis_suspend"}
	names := map[string]bool{}
	for _, t := range r.ToolsList() {
		names[t.Name] = true
	}
	for _, f := range forbidden {
		if names[f] {
			t.Errorf("S11: forbidden tool %q present in ToolsList", f)
		}
	}
	// Hidden list contains them
	hidden := map[string]bool{}
	for _, n := range r.HiddenNames() {
		hidden[n] = true
	}
	for _, f := range forbidden {
		if !hidden[f] {
			t.Errorf("S11: forbidden tool %q missing from HiddenNames", f)
		}
	}
}

func TestF6MCPToolsListHas5Visible(t *testing.T) {
	r := NewF6MCPRegistry()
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

func TestF6MCPDispatchHidden(t *testing.T) {
	// Hidden tools must still be reachable via Dispatch.
	r := NewF6MCPRegistry()
	out, err := r.Dispatch(t.Context(), "aegis_approve", json.RawMessage(`{}`))
	if err != nil {
		t.Fatalf("dispatch hidden: %v", err)
	}
	m, ok := out.(map[string]any)
	if !ok {
		t.Fatalf("expected map, got %T", out)
	}
	if _, ok := m["approved"]; !ok {
		t.Errorf("expected approved key in %v", m)
	}
}

func TestF6MCPDispatchUnknown(t *testing.T) {
	r := NewF6MCPRegistry()
	_, err := r.Dispatch(t.Context(), "nope", nil)
	if err == nil || !strings.Contains(err.Error(), "unknown tool") {
		t.Errorf("got %v want unknown tool error", err)
	}
}

func TestF6MCPToolRoutesMount(t *testing.T) {
	app := fiber.New()
	r := NewF6MCPRegistry()
	RegisterMCPToolRoutes(app, r)

	// GET /mcp/tools
	req := httptest.NewRequest(http.MethodGet, "/mcp/tools", nil)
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

	// POST /mcp/tools/aegis_dispatch
	body := bytes.NewReader([]byte(`{"prompt":"hi"}`))
	req2 := httptest.NewRequest(http.MethodPost, "/mcp/tools/aegis_dispatch", body)
	req2.Header.Set("Content-Type", "application/json")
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
