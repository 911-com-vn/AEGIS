package router

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/memory"
	"github.com/gofiber/fiber/v3"
)

func newMemoryTestApp(t *testing.T, principal *auth.Principal) (*fiber.App, *memory.MemoryFallbackStore, *memory.MemorySessionStore) {
	t.Helper()
	app := fiber.New()
	if principal != nil {
		app.Use(func(c fiber.Ctx) error {
			c.Locals("auth.principal", *principal)
			return c.Next()
		})
	}
	st := memory.NewMemoryFallbackStore()
	sSt := memory.NewMemorySessionStore()
	api := app.Group("/api/v1")
	RegisterMemoryControlPlaneRoutes(api, st, nil)
	RegisterMemorySessionRoutes(api, sSt, nil)
	return app, st, sSt
}

func doMemJSON(t *testing.T, app *fiber.App, method, path, body string) *http.Response {
	t.Helper()
	req := httptest.NewRequest(method, path, bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("app.Test %s %s: %v", method, path, err)
	}
	return resp
}

func TestMemoryRoutes_SecurityHardening(t *testing.T) {
	human := auth.Principal{ID: "usr_alice", Kind: auth.KindHuman, Workspaces: []string{"ws_a"}}
	agent := auth.Principal{ID: "agt_bot1", Kind: auth.KindAgent, Workspaces: []string{"ws_a"}}

	appHuman, st, sSt := newMemoryTestApp(t, &human)

	// R17 stealth 404 on unauthorized workspace.
	if resp := doMemJSON(t, appHuman, http.MethodGet, "/api/v1/workspaces/ws_other/memories", ""); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 R17 stealth on ws_other, got %d", resp.StatusCode)
	}

	// P0-1: Client-supplied id must be ignored; server mints mem_* ID.
	resp := doMemJSON(t, appHuman, http.MethodPost, "/api/v1/workspaces/ws_a/memories",
		`{"id":"mem_spoofed","scope_kind":"workspace","scope_id":"ws_a","kind":"rule","title":"T","content":"Human locked rule","locked":true}`)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201, got %d", resp.StatusCode)
	}
	var created struct {
		Memory memory.MemoryEntry `json:"memory"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&created)
	if created.Memory.ID == "mem_spoofed" || !strings.HasPrefix(created.Memory.ID, "mem_") {
		t.Fatalf("expected server-generated mem_* ID, got %q", created.Memory.ID)
	}

	// Mount agent app sharing the same stores.
	appAgent := fiber.New()
	appAgent.Use(func(c fiber.Ctx) error {
		c.Locals("auth.principal", agent)
		return c.Next()
	})
	apiAgent := appAgent.Group("/api/v1")
	RegisterMemoryControlPlaneRoutes(apiAgent, st, nil)
	RegisterMemorySessionRoutes(apiAgent, sSt, nil)

	// P0-2: Agent cannot write to workspace scope.
	if r := doMemJSON(t, appAgent, http.MethodPost, "/api/v1/workspaces/ws_a/memories",
		`{"scope_kind":"workspace","scope_id":"ws_a","kind":"rule","content":"evil","locked":true}`); r.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for agent writing workspace scope, got %d", r.StatusCode)
	}

	// P0-2: Agent writing own scope has locked & user_saved forced false.
	rOwn := doMemJSON(t, appAgent, http.MethodPost, "/api/v1/workspaces/ws_a/memories",
		`{"scope_kind":"agent","scope_id":"agt_bot1","kind":"fact","title":"Self Fact","content":"Implementer note","locked":true,"provenance":{"work_item_id":"wi_99"}}`)
	if rOwn.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201 for agent own scope, got %d", rOwn.StatusCode)
	}
	var ownCreated struct {
		Memory memory.MemoryEntry `json:"memory"`
	}
	_ = json.NewDecoder(rOwn.Body).Decode(&ownCreated)
	if ownCreated.Memory.Locked || ownCreated.Memory.UserSaved {
		t.Fatalf("agent entry must have locked=false and user_saved=false, got %+v", ownCreated.Memory)
	}

	// P0-2: Agent cannot archive/patch human's locked workspace entry.
	if r := doMemJSON(t, appAgent, http.MethodPatch, "/api/v1/workspaces/ws_a/memories/"+created.Memory.ID,
		`{"archived":true}`); r.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for agent archiving human locked entry, got %d", r.StatusCode)
	}

	// P0-2: Agent cannot curate workspace-wide.
	if r := doMemJSON(t, appAgent, http.MethodPost, "/api/v1/workspaces/ws_a/memories/curate", `{"max_active":1}`); r.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for agent workspace-wide curate, got %d", r.StatusCode)
	}

	// P1-2: Blind review must omit agent's KindFact on wi_99 while keeping human's locked workspace rule.
	rHyd := doMemJSON(t, appHuman, http.MethodPost, "/api/v1/workspaces/ws_a/memories/hydrate",
		`{"agent_id":"agt_bot1","work_item_id":"wi_99","blind_review":true}`)
	if rHyd.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 hydrate, got %d", rHyd.StatusCode)
	}
	var hyd memory.HydrateResult
	_ = json.NewDecoder(rHyd.Body).Decode(&hyd)
	if strings.Contains(hyd.PromptBlock, "Implementer note") {
		t.Fatalf("blind review leaked KindFact from same work_item_id: %s", hyd.PromptBlock)
	}
	if !strings.Contains(hyd.PromptBlock, "Human locked rule") {
		t.Fatalf("blind review dropped locked human workspace rule: %s", hyd.PromptBlock)
	}

	// P2-1: Malformed JSON on /curate must return 400.
	if r := doMemJSON(t, appHuman, http.MethodPost, "/api/v1/workspaces/ws_a/memories/curate", `{bad`); r.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 on malformed JSON curate, got %d", r.StatusCode)
	}

	// P0-3: Agent cannot upsert or rotate another agent's task session, and negative counters are rejected 400.
	if r := doMemJSON(t, appAgent, http.MethodPost, "/api/v1/workspaces/ws_a/task-sessions/upsert",
		`{"agent_id":"agt_other","adapter_type":"opencode","task_key":"wi_1","run_count":1}`); r.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for cross-agent session upsert, got %d", r.StatusCode)
	}
	if r := doMemJSON(t, appAgent, http.MethodPost, "/api/v1/workspaces/ws_a/task-sessions/upsert",
		`{"agent_id":"agt_bot1","adapter_type":"opencode","task_key":"wi_1","run_count":-5}`); r.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for negative run_count, got %d", r.StatusCode)
	}
}
