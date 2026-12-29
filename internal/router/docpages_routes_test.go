package router

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/authz"
	"github.com/aegis/aegis/internal/docpages"
)

func TestDocPagesRoutesAndMCPToolsEndToEnd(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("AEGIS_TEST_PG"))
	if dsn == "" {
		t.Skip("AEGIS_TEST_PG not set")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("connect test pg: %v", err)
	}
	defer pool.Close()

	suffix := fmt.Sprintf("%d", time.Now().UnixNano())
	wsA := "ws_docroute_a_" + suffix
	wsB := "ws_docroute_b_" + suffix
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM page_revisions WHERE page_id IN (SELECT p.id FROM pages p JOIN page_spaces s ON s.id = p.space_id WHERE s.workspace_id IN ($1, $2))`, wsA, wsB)
		_, _ = pool.Exec(ctx, `DELETE FROM pages WHERE space_id IN (SELECT id FROM page_spaces WHERE workspace_id IN ($1, $2))`, wsA, wsB)
		_, _ = pool.Exec(ctx, `DELETE FROM page_spaces WHERE workspace_id IN ($1, $2)`, wsA, wsB)
	})

	var current auth.Principal
	app := fiber.New()
	api := app.Group("/api/v1", func(c fiber.Ctx) error {
		c.Locals("auth.principal", current)
		return c.Next()
	})
	deps := DocPagesDeps{Store: docpages.New(pool)}
	RegisterDocPagesRoutes(api, deps)

	reg := NewMCPRegistry()
	RegisterDocPagesMCPTools(reg, deps)

	req := func(method, path string, body any) (int, []byte) {
		var r io.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			r = bytes.NewReader(b)
		}
		httpReq := httptest.NewRequest(method, path, r)
		httpReq.Header.Set("Content-Type", "application/json")
		resp, err := app.Test(httpReq, fiber.TestConfig{Timeout: 15 * time.Second})
		if err != nil {
			t.Fatalf("%s %s: %v", method, path, err)
		}
		defer resp.Body.Close()
		out, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, out
	}

	adminA := auth.Principal{ID: "usr_admin_a", Kind: auth.KindHuman, Workspaces: []string{wsA}, Flags: []string{authz.AdminFlag}}
	memberA := auth.Principal{ID: "usr_member_a", Kind: auth.KindHuman, Workspaces: []string{wsA}}
	memberB := auth.Principal{ID: "usr_member_b", Kind: auth.KindHuman, Workspaces: []string{wsB}}

	// Non-admin member cannot ingest.
	current = memberA
	if st, _ := req("POST", "/api/v1/workspaces/"+wsA+"/docs/ingest", map[string]any{
		"files": []map[string]any{{"path": "guide.md", "content": "# Guide\nHello\n"}},
	}); st != http.StatusForbidden {
		t.Fatalf("member ingest status = %d, want 403", st)
	}

	// Admin ingests a Markdown page.
	current = adminA
	st, raw := req("POST", "/api/v1/workspaces/"+wsA+"/docs/ingest", map[string]any{
		"files": []map[string]any{
			{"path": "ops/backup.md", "content": "# Backup Policy\nSnapshots run nightly at 02:00 UTC.\n"},
		},
	})
	if st != http.StatusOK {
		t.Fatalf("admin ingest status = %d body=%s", st, raw)
	}

	// Member of wsB gets 404 on wsA docs (workspace isolation).
	current = memberB
	if st, _ := req("GET", "/api/v1/workspaces/"+wsA+"/docs", nil); st != http.StatusNotFound {
		t.Fatalf("cross-workspace tree status = %d, want 404", st)
	}

	// Member of wsA searches and verifies citation via REST.
	current = memberA
	st, raw = req("GET", "/api/v1/workspaces/"+wsA+"/docs/search?q=nightly", nil)
	if st != http.StatusOK {
		t.Fatalf("search status = %d body=%s", st, raw)
	}
	var sr docpages.SearchResult
	if err := json.Unmarshal(raw, &sr); err != nil || len(sr.Hits) != 1 || sr.Hits[0].Revision != 1 {
		t.Fatalf("unexpected search response: err=%v sr=%+v", err, sr)
	}

	// MCP tools: aegis_docs_search & aegis_docs_read return revision + sha256.
	agentCtx := auth.WithPrincipal(ctx, auth.Principal{ID: "agt_1", Kind: auth.KindAgent, Workspaces: []string{wsA}, RunID: "run_1"})
	readOut, err := reg.Dispatch(agentCtx, "aegis_docs_read", json.RawMessage(`{"path":"ops/backup.md"}`))
	if err != nil {
		t.Fatalf("aegis_docs_read: %v", err)
	}
	m, ok := readOut.(fiber.Map)
	if !ok || m["revision"] != 1 || m["sha256"] == "" {
		t.Fatalf("unexpected aegis_docs_read output: %#v", readOut)
	}

	// Cross-workspace MCP read must fail with 404.
	agentCtxB := auth.WithPrincipal(ctx, auth.Principal{ID: "agt_2", Kind: auth.KindAgent, Workspaces: []string{wsB}, RunID: "run_2"})
	if _, err := reg.Dispatch(agentCtxB, "aegis_docs_read", json.RawMessage(`{"workspace_id":"`+wsA+`","path":"ops/backup.md"}`)); err == nil {
		t.Fatalf("expected cross-workspace aegis_docs_read to fail")
	}

	// Admin updates page to revision 2 -> verify-citations reports changed.
	current = adminA
	st, raw = req("PUT", "/api/v1/workspaces/"+wsA+"/docs/page", map[string]any{
		"path":          "ops/backup.md",
		"base_revision": 1,
		"content":       "# Backup Policy\nSnapshots run nightly at 03:00 UTC.\n",
		"comment":       "shift window",
	})
	if st != http.StatusOK {
		t.Fatalf("update page status = %d body=%s", st, raw)
	}

	current = memberA
	st, raw = req("POST", "/api/v1/workspaces/"+wsA+"/docs/verify-citations", map[string]any{
		"citations": []map[string]any{
			{"path": "ops/backup.md", "revision": 1, "sha256": sr.Hits[0].SHA256},
		},
	})
	if st != http.StatusOK {
		t.Fatalf("verify-citations status = %d body=%s", st, raw)
	}
	var vr struct {
		AllValid bool                      `json:"all_valid"`
		Results  []docpages.CitationStatus `json:"results"`
	}
	if err := json.Unmarshal(raw, &vr); err != nil || vr.AllValid || len(vr.Results) != 1 || vr.Results[0].Status != docpages.CitationChanged {
		t.Fatalf("expected citation changed, got %+v", vr)
	}
}
