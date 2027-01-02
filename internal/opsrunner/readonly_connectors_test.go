package opsrunner

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type fakeSQLTx struct{ stmts []string }

func (t *fakeSQLTx) Exec(_ context.Context, s string) error { t.stmts = append(t.stmts, s); return nil }
func (t *fakeSQLTx) Query(_ context.Context, s string) ([]map[string]any, error) {
	t.stmts = append(t.stmts, s)
	return []map[string]any{{"invoice_no": "INV-1"}}, nil
}
func (t *fakeSQLTx) Rollback() error { return nil }
func testSpec(id string) ConnectorSpec {
	return ConnectorSpec{ID: id, ReadOnly: true, QueryTimeout: 50 * time.Millisecond, AuthorityUserID: "usr_cfo"}
}
func wantErr(t *testing.T, err, target error) {
	t.Helper()
	if !errors.Is(err, target) {
		t.Fatalf("expected %v, got %v", target, err)
	}
}
func TestSQLConnectorsReadOnly(t *testing.T) {
	ctx := context.Background()
	for _, spec := range []ConnectorSpec{{ID: "ws", Write: true}, {ID: "ws"}, {ID: "ws", ReadOnly: true, AuthorityUserID: "svc_bot"}, {ID: "ws", ReadOnly: true, AuthorityUserID: "usr_cfo", QueryTimeout: -1}} {
		if err := NewDualModeRegistry(ContextModeAgent, nil).Register(NewWorkspaceTableConnector(nil, spec)); err == nil {
			t.Fatalf("registry accepted %+v", spec)
		}
	}
	tx := &fakeSQLTx{}
	pg := NewPGReadOnlyViewConnector(func(context.Context) (ReadOnlySQLTx, error) { return tx, nil }, testSpec("erp_pg"))
	req := QueryRequest{WorkspaceID: "ws_1", PrincipalID: "usr_cfo", Params: map[string]any{"sql": "SELECT invoice_no FROM erp_invoices"}}
	if ans, err := pg.Query(ctx, req); err != nil || len(ans.Rows) != 1 || len(tx.stmts) != 2 {
		t.Fatalf("select failed: %+v err=%v stmts=%v", ans, err, tx.stmts)
	}
	prefix := tx.stmts[0]
	if !strings.Contains(prefix, "SET TRANSACTION READ ONLY") || !strings.Contains(prefix, "statement_timeout = '50ms'") || !strings.Contains(prefix, "app.authority_user = 'usr_cfo'") {
		t.Fatalf("unsafe transaction prefix: %q", prefix)
	}
	tx.stmts = nil
	for _, sql := range []string{"DELETE FROM erp_invoices", "SELECT 1; DROP TABLE erp_invoices", "UPDATE t SET a = 1", "WITH x AS (SELECT 1) INSERT INTO t SELECT * FROM x"} {
		req.Params["sql"] = sql
		if _, err := pg.Query(ctx, req); !errors.Is(err, ErrContextReadOnly) {
			t.Fatalf("%q: expected ErrContextReadOnly, got %v", sql, err)
		}
	}
	if len(tx.stmts) != 0 {
		t.Fatalf("rejected SQL reached the database: %v", tx.stmts)
	}
	reader := func(_ context.Context, _, slug string, _ int) ([]map[string]any, []string, error) {
		return []map[string]any{{"id": "wrec_1"}}, map[string][]string{"finance_invoices": {"usr_cfo"}, "people_records": {"usr_people"}}[slug], nil
	}
	ws := NewWorkspaceTableConnector(reader, testSpec("ws_tables"))
	req = QueryRequest{WorkspaceID: "ws_1", PrincipalID: "usr_cfo", Params: map[string]any{"table": "finance_invoices"}}
	if ans, err := ws.Query(ctx, req); err != nil || len(ans.Rows) != 1 {
		t.Fatalf("authorized read failed: %+v err=%v", ans, err)
	}
	req.Params["table"] = "people_records"
	if _, err := ws.Query(ctx, req); !errors.Is(err, ErrContextUnauthorized) {
		t.Fatalf("table policy not enforced: %v", err)
	}
	req.Params = map[string]any{"table": "finance_invoices", "action": "delete"}
	if _, err := ws.Query(ctx, req); !errors.Is(err, ErrContextReadOnly) {
		t.Fatalf("expected ErrContextReadOnly, got %v", err)
	}
}
func TestHTTPGetOnlyTimeoutAndModes(t *testing.T) {
	hits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		if r.Method != http.MethodGet || r.Header.Get(AuthorityUserHeader) != "usr_cfo" {
			t.Errorf("unexpected %s with authority %q", r.Method, r.Header.Get(AuthorityUserHeader))
		}
		if r.URL.Query().Get("slow") == "1" {
			time.Sleep(2 * time.Second)
		}
		_, _ = w.Write([]byte(`{"files":[{"id":"f1"}]}`))
	}))
	defer srv.Close()
	ctx, req := context.Background(), QueryRequest{WorkspaceID: "ws_1", PrincipalID: "usr_cfo", Params: map[string]any{"service": "drive"}}
	gdrive := NewGoogleWorkspaceReadConnector(testSpec("gdrive"), srv.URL, srv.Client())
	erp := NewOpenAPIGetConnector(testSpec("erp_api"), srv.URL, []string{"/v1/orders"}, srv.Client())
	reg := NewDualModeRegistry(ContextModeTools, nil)
	for _, c := range []ReadOnlyConnector{erp, gdrive} {
		if err := reg.Register(c); err != nil {
			t.Fatal(err)
		}
	}
	if tools := reg.ToolDefinitions(); len(tools) != 2 || tools[0].Name != "read_erp_api" || tools[1].Name != "read_gdrive" {
		t.Fatalf("tools mode exposure: %+v", tools)
	}
	agent := NewDualModeRegistry(ContextModeAgent, nil)
	_ = agent.Register(gdrive)
	if tools := agent.ToolDefinitions(); len(tools) != 1 || tools[0].Name != "query_business_context" {
		t.Fatalf("agent mode exposure: %+v", tools)
	}
	if ans, err := reg.Query(ctx, "gdrive", req); err != nil || len(ans.Rows) != 1 || ans.Rows[0]["id"] != "f1" {
		t.Fatalf("google read: %+v err=%v", ans, err)
	}
	req.PrincipalID = "usr_intern"
	_, err := reg.Query(ctx, "gdrive", req)
	wantErr(t, err, ErrContextUnauthorized)
	req.PrincipalID, req.Params = "usr_cfo", map[string]any{"path": "/v1/orders", "method": "POST"}
	_, err = reg.Query(ctx, "erp_api", req)
	wantErr(t, err, ErrContextReadOnly)
	req.Params = map[string]any{"path": "/v1/admin"}
	_, err = reg.Query(ctx, "erp_api", req)
	wantErr(t, err, ErrContextUnauthorized)
	if hits != 1 {
		t.Fatalf("rejected calls reached the server: %d", hits)
	}
	req.Params = map[string]any{"path": "/v1/orders", "query": map[string]any{"slow": "1"}}
	_, err = reg.Query(ctx, "erp_api", req)
	wantErr(t, err, ErrContextTimeout)
}
