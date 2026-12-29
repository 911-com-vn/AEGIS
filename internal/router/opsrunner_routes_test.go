package router

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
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
	"github.com/aegis/aegis/internal/opsrunner"
)

func TestOpsRunnerRoutesAndMCPToolEndToEndPostgres(t *testing.T) {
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
	ws := "ws_ag23_rtr_" + suffix
	tblID := "wtbl_rtr_" + suffix
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM ws_records WHERE workspace_id = $1`, ws)
		_, _ = pool.Exec(context.Background(), `DELETE FROM ws_tables WHERE workspace_id = $1`, ws)
	})

	if _, err := pool.Exec(ctx, `
		INSERT INTO ws_tables (id, workspace_id, slug, display_name, access_policy)
		VALUES ($1, $2, 'finance_expenses', 'Finance Expenses', '{"department":"finance","allowed_principals":["usr_cfo"]}'::jsonb)
	`, tblID, ws); err != nil {
		t.Fatalf("seed ws_tables: %v", err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO ws_records (id, workspace_id, table_id, data, created_by, updated_by)
		VALUES ($1, $2, $3, '{"expense_id":"EXP-01","category":"travel","amount_usd":350}'::jsonb, 'usr_cfo', 'usr_cfo')
	`, "wrec_exp1_"+suffix, ws, tblID); err != nil {
		t.Fatalf("seed ws_records: %v", err)
	}

	reg := opsrunner.NewProviderRegistry(nil)
	if err := reg.Register(opsrunner.NewFinanceWorkspaceProvider(pool, nil)); err != nil {
		t.Fatalf("register provider: %v", err)
	}
	deps := OpsRunnerDeps{Registry: reg}

	app := fiber.New()
	api := app.Group("/api/v1", func(c fiber.Ctx) error {
		who := c.Get("X-Test-User")
		wsHdr := c.Get("X-Test-WS")
		c.Locals("auth.principal", auth.Principal{
			ID:         who,
			Kind:       auth.KindHuman,
			Workspaces: []string{wsHdr},
		})
		return c.Next()
	})
	RegisterOpsRunnerRoutes(api, deps)

	mcpReg := NewMCPRegistry()
	RegisterOpsRunnerMCPTools(mcpReg, deps)

	// 1. GET /ops/providers returns read-only finance_records.
	req := httptest.NewRequest(http.MethodGet, "/api/v1/workspaces/"+ws+"/ops/providers", nil)
	req.Header.Set("X-Test-User", "usr_cfo")
	req.Header.Set("X-Test-WS", ws)
	resp, err := app.Test(req, fiber.TestConfig{Timeout: 15 * time.Second})
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /ops/providers status=%v err=%v", resp, err)
	}
	var provBody struct {
		Providers []struct {
			ID    string `json:"id"`
			Read  bool   `json:"read"`
			Write bool   `json:"write"`
		} `json:"providers"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&provBody); err != nil {
		t.Fatalf("decode providers: %v", err)
	}
	if len(provBody.Providers) != 1 || provBody.Providers[0].ID != opsrunner.DefaultFinanceProviderID || !provBody.Providers[0].Read || provBody.Providers[0].Write {
		t.Fatalf("unexpected providers body: %+v", provBody)
	}

	// 2. POST /ops/query authorized caller succeeds.
	qPayload := []byte(`{"provider":"finance_records","table":"finance_expenses","search":"travel"}`)
	req2 := httptest.NewRequest(http.MethodPost, "/api/v1/workspaces/"+ws+"/ops/query", bytes.NewReader(qPayload))
	req2.Header.Set("Content-Type", "application/json")
	req2.Header.Set("X-Test-User", "usr_cfo")
	req2.Header.Set("X-Test-WS", ws)
	resp2, err := app.Test(req2, fiber.TestConfig{Timeout: 15 * time.Second})
	if err != nil || resp2.StatusCode != http.StatusOK {
		t.Fatalf("POST /ops/query authorized status=%v err=%v", resp2, err)
	}
	var ansBody struct {
		Answer opsrunner.QueryAnswer `json:"answer"`
	}
	if err := json.NewDecoder(resp2.Body).Decode(&ansBody); err != nil {
		t.Fatalf("decode answer: %v", err)
	}
	if len(ansBody.Answer.Rows) != 1 {
		t.Fatalf("expected 1 expense row, got %+v", ansBody.Answer)
	}

	// 3. POST /ops/query unauthorized principal returns 403.
	req3 := httptest.NewRequest(http.MethodPost, "/api/v1/workspaces/"+ws+"/ops/query", bytes.NewReader(qPayload))
	req3.Header.Set("Content-Type", "application/json")
	req3.Header.Set("X-Test-User", "usr_intern")
	req3.Header.Set("X-Test-WS", ws)
	resp3, err := app.Test(req3, fiber.TestConfig{Timeout: 15 * time.Second})
	if err != nil || resp3.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for unauthorized user, got status=%d err=%v", resp3.StatusCode, err)
	}

	// 4. POST /ops/query cross-workspace returns 404.
	req4 := httptest.NewRequest(http.MethodPost, "/api/v1/workspaces/"+ws+"/ops/query", bytes.NewReader(qPayload))
	req4.Header.Set("Content-Type", "application/json")
	req4.Header.Set("X-Test-User", "usr_cfo")
	req4.Header.Set("X-Test-WS", "ws_other")
	resp4, err := app.Test(req4, fiber.TestConfig{Timeout: 15 * time.Second})
	if err != nil || resp4.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 for cross-workspace, got status=%d err=%v", resp4.StatusCode, err)
	}

	// 5. MCP tool aegis_ops_query succeeds for authorized principal and blocks unauthorized principal.
	cfoCtx := auth.WithPrincipal(ctx, auth.Principal{ID: "usr_cfo", Kind: auth.KindHuman, Workspaces: []string{ws}})
	mcpRes, err := mcpReg.Dispatch(cfoCtx, "aegis_ops_query", json.RawMessage(`{"workspace_id":"`+ws+`","table":"finance_expenses","search":"EXP-01"}`))
	if err != nil {
		t.Fatalf("aegis_ops_query authorized failed: %v", err)
	}
	resMap, _ := mcpRes.(fiber.Map)
	mcpAns, _ := resMap["answer"].(opsrunner.QueryAnswer)
	if len(mcpAns.Rows) != 1 {
		t.Fatalf("expected 1 MCP row, got %+v", mcpRes)
	}

	internCtx := auth.WithPrincipal(ctx, auth.Principal{ID: "usr_intern", Kind: auth.KindHuman, Workspaces: []string{ws}})
	if _, err := mcpReg.Dispatch(internCtx, "aegis_ops_query", json.RawMessage(`{"workspace_id":"`+ws+`","table":"finance_expenses"}`)); err == nil {
		t.Fatal("expected aegis_ops_query to deny usr_intern")
	} else {
		var toolErr *mcpToolError
		if !errors.As(err, &toolErr) || toolErr.status != http.StatusForbidden {
			t.Fatalf("expected 403 mcpToolError, got %v", err)
		}
	}

	// 6. Service account scope enforcement: requires authz.ScopeDataRead.
	saNoScope := auth.Principal{ID: "svc_1", ServiceAccountID: "svc_1", Flags: []string{authz.ScopeFactoryRead}}
	if ok, err := serviceAccountMayUseTool(ctx, saNoScope, "aegis_ops_query", []byte(`{}`)); err != nil || ok {
		t.Fatalf("service account without data:read must not call aegis_ops_query: ok=%v err=%v", ok, err)
	}
	saRead := auth.Principal{ID: "svc_2", ServiceAccountID: "svc_2", Flags: []string{authz.ScopeDataRead}}
	if ok, err := serviceAccountMayUseTool(ctx, saRead, "aegis_ops_query", []byte(`{}`)); err != nil || !ok {
		t.Fatalf("service account with data:read should call aegis_ops_query: ok=%v err=%v", ok, err)
	}
}
