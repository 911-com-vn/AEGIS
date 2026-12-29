package opsrunner

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestFinanceWorkspaceProviderEndToEndPostgres(t *testing.T) {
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
	wsFin := "ws_ag23_fin_" + suffix
	wsOther := "ws_ag23_oth_" + suffix
	tblFinID := "wtbl_fin_" + suffix
	tblHRID := "wtbl_hr_" + suffix
	tblOtherID := "wtbl_oth_" + suffix

	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM ws_records WHERE workspace_id IN ($1, $2)`, wsFin, wsOther)
		_, _ = pool.Exec(context.Background(), `DELETE FROM ws_tables WHERE workspace_id IN ($1, $2)`, wsFin, wsOther)
	})

	// Seed Finance table (restricted to usr_cfo and usr_acct), HR table, and another workspace's Finance table.
	if _, err := pool.Exec(ctx, `
		INSERT INTO ws_tables (id, workspace_id, slug, display_name, access_policy)
		VALUES
		  ($1, $2, 'finance_invoices', 'Finance Invoices', '{"department":"finance","allowed_principals":["usr_cfo","usr_acct"]}'::jsonb),
		  ($3, $2, 'people_records', 'People Records', '{"department":"people","allowed_principals":["usr_people"]}'::jsonb),
		  ($4, $5, 'finance_invoices', 'Other Workspace Finance', '{"department":"finance"}'::jsonb)
	`, tblFinID, wsFin, tblHRID, tblOtherID, wsOther); err != nil {
		t.Fatalf("seed ws_tables: %v", err)
	}

	if _, err := pool.Exec(ctx, `
		INSERT INTO ws_records (id, workspace_id, table_id, data, created_by, updated_by)
		VALUES
		  ($1, $2, $3, '{"invoice_no":"INV-2026-01","vendor":"CloudCorp","amount_vnd":15000000,"status":"unpaid"}'::jsonb, 'usr_acct', 'usr_acct'),
		  ($4, $2, $3, '{"invoice_no":"INV-2026-02","vendor":"OfficePlus","amount_vnd":4200000,"status":"paid"}'::jsonb, 'usr_acct', 'usr_acct'),
		  ($5, $2, $6, '{"employee":"Alice","salary_vnd":50000000}'::jsonb, 'usr_people', 'usr_people'),
		  ($7, $8, $9, '{"invoice_no":"INV-SECRET-99","vendor":"OtherTenant","status":"unpaid"}'::jsonb, 'usr_other', 'usr_other')
	`,
		"wrec_inv1_"+suffix, wsFin, tblFinID,
		"wrec_inv2_"+suffix,
		"wrec_hr1_"+suffix, tblHRID,
		"wrec_oth1_"+suffix, wsOther, tblOtherID,
	); err != nil {
		t.Fatalf("seed ws_records: %v", err)
	}

	aud := &captureAudit{}
	reg := NewProviderRegistry(aud)
	if err := reg.Register(NewFinanceWorkspaceProvider(pool, nil)); err != nil {
		t.Fatalf("register finance provider: %v", err)
	}

	specs := reg.Specs()
	if len(specs) != 1 || specs[0].ID != DefaultFinanceProviderID || !specs[0].Read || specs[0].Write {
		t.Fatalf("unexpected specs: %+v", specs)
	}

	// 1. Overview catalog for usr_cfo lists ONLY finance_invoices in wsFin.
	overview, err := reg.Query(ctx, DefaultFinanceProviderID, QueryRequest{
		WorkspaceID: wsFin, PrincipalID: "usr_cfo", RunID: "run_ag23_1", Question: "list tables",
	})
	if err != nil {
		t.Fatalf("overview query failed: %v", err)
	}
	if len(overview.Rows) != 1 || overview.Rows[0]["table"] != "finance_invoices" {
		t.Fatalf("expected only finance_invoices in catalog, got %+v", overview.Rows)
	}

	// 2. Authorized JSONB filter query returns only the matching unpaid invoice.
	unpaid, err := reg.Query(ctx, DefaultFinanceProviderID, QueryRequest{
		WorkspaceID: wsFin, PrincipalID: "usr_cfo", RunID: "run_ag23_2", Question: "unpaid invoices",
		Params: map[string]any{"table": "finance_invoices", "filter": map[string]any{"status": "unpaid"}},
	})
	if err != nil {
		t.Fatalf("filtered query failed: %v", err)
	}
	if len(unpaid.Rows) != 1 {
		t.Fatalf("expected 1 unpaid invoice, got %d: %+v", len(unpaid.Rows), unpaid.Rows)
	}
	dataMap, _ := unpaid.Rows[0]["data"].(map[string]any)
	if dataMap["invoice_no"] != "INV-2026-01" {
		t.Fatalf("expected INV-2026-01, got %+v", dataMap)
	}

	// 3. Pagination & Truncated flag enforced.
	paged, err := reg.Query(ctx, DefaultFinanceProviderID, QueryRequest{
		WorkspaceID: wsFin, PrincipalID: "usr_acct", RunID: "run_ag23_3", Question: "all",
		Params: map[string]any{"table": "finance_invoices", "limit": 1},
	})
	if err != nil || len(paged.Rows) != 1 || !paged.Truncated {
		t.Fatalf("expected 1 truncated row, got ans=%+v err=%v", paged, err)
	}

	// 4. Unauthorized caller (not in table's allowed_principals) is rejected fail-closed.
	if _, err := reg.Query(ctx, DefaultFinanceProviderID, QueryRequest{
		WorkspaceID: wsFin, PrincipalID: "usr_intern", RunID: "run_ag23_4", Question: "list",
		Params: map[string]any{"table": "finance_invoices"},
	}); !errors.Is(err, ErrContextUnauthorized) {
		t.Fatalf("expected ErrContextUnauthorized for usr_intern, got %v", err)
	}

	// 5. Cross-department query (HR table via Finance provider) is rejected.
	if _, err := reg.Query(ctx, DefaultFinanceProviderID, QueryRequest{
		WorkspaceID: wsFin, PrincipalID: "usr_cfo", RunID: "run_ag23_5", Question: "list",
		Params: map[string]any{"table": "people_records"},
	}); !errors.Is(err, ErrContextUnauthorized) {
		t.Fatalf("expected ErrContextUnauthorized for people_records, got %v", err)
	}

	// 6. Write intent is rejected fail-closed.
	if _, err := reg.Query(ctx, DefaultFinanceProviderID, QueryRequest{
		WorkspaceID: wsFin, PrincipalID: "usr_cfo", RunID: "run_ag23_6", Question: "delete all",
		Params: map[string]any{"table": "finance_invoices", "action": "delete"},
	}); !errors.Is(err, ErrContextReadOnly) {
		t.Fatalf("expected ErrContextReadOnly for write attempt, got %v", err)
	}

	// 7. Cross-workspace search never leaks records from wsOther.
	cross, err := reg.Query(ctx, DefaultFinanceProviderID, QueryRequest{
		WorkspaceID: wsFin, PrincipalID: "usr_cfo", RunID: "run_ag23_7",
		Params: map[string]any{"search": "INV-SECRET-99"},
	})
	if err != nil || len(cross.Rows) != 0 {
		t.Fatalf("cross-workspace leak detected: rows=%+v err=%v", cross.Rows, err)
	}

	// 8. End-to-end Profile A Runner.Execute with StepContextQuery.
	runner := &Runner{Providers: reg, Audit: aud}
	results, err := runner.Execute(ctx, Plan{
		RunID:       "run_ag23_plan",
		WorkspaceID: wsFin,
		PrincipalID: "usr_cfo",
		Steps: []Step{
			{
				ID:       "q1",
				Kind:     StepContextQuery,
				Provider: DefaultFinanceProviderID,
				Table:    "finance_invoices",
				Question: "CloudCorp",
			},
		},
	})
	if err != nil {
		t.Fatalf("Runner.Execute StepContextQuery failed: %v", err)
	}
	if len(results) != 1 || results[0].Status != "ok" || results[0].Ref != DefaultFinanceProviderID {
		t.Fatalf("unexpected step result: %+v", results)
	}
	ans, ok := results[0].Output.(QueryAnswer)
	if !ok || len(ans.Rows) != 1 {
		t.Fatalf("expected 1 CloudCorp row in StepResult.Output, got %#v", results[0].Output)
	}

	// Every query and step execution produced audit records.
	if len(aud.entries) < 8 {
		t.Fatalf("expected >=8 audit entries, got %d: %v", len(aud.entries), aud.entries)
	}
}
