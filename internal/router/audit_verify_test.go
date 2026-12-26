package router

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/auth"
	"github.com/gofiber/fiber/v3"
)

type chainTestLedger struct {
	audit.NoopLedger
	rows []audit.ChainRow
}

func (l *chainTestLedger) ReplayChain(_ context.Context, _ int64, limit int) ([]audit.ChainRow, error) {
	if limit > 0 && limit < len(l.rows) {
		return append([]audit.ChainRow{}, l.rows[:limit]...), nil
	}
	return append([]audit.ChainRow{}, l.rows...), nil
}

func buildValidChain(events []audit.Event) []audit.ChainRow {
	rows := make([]audit.ChainRow, 0, len(events))
	prev := audit.GenesisHash
	for i, ev := range events {
		h := audit.HashChain(prev, ev)
		rows = append(rows, audit.ChainRow{
			Seq:      int64(i + 1),
			Event:    ev,
			PrevHash: prev,
			RowHash:  h,
		})
		prev = h
	}
	return rows
}

func TestAuditVerifyAndEnrichedFilters(t *testing.T) {
	base := time.Date(2026, 12, 26, 1, 0, 0, 0, time.UTC)
	events := []audit.Event{
		{
			OccurredAt:     base,
			WorkspaceID:    "ws_default",
			PrincipalID:    "usr_admin",
			AuthorityChain: []string{"usr_admin"},
			Action:         "run.dispatch",
			RunID:          "run_01",
			TaskID:         "tsk_01",
			Outcome:        "ok",
		},
		{
			OccurredAt:     base.Add(10 * time.Minute),
			WorkspaceID:    "ws_ops",
			PrincipalID:    "agt_bot",
			AuthorityChain: []string{"usr_admin", "agt_bot"},
			Action:         "approval.request",
			ApprovalID:     "apr_01",
			Outcome:        "deny",
		},
	}
	ledger := &chainTestLedger{rows: buildValidChain(events)}
	idp := auth.NewMockProvider([]byte("audit-verify-secret-32-bytes-ok!"), "iss", "aud")
	app := fiber.New()
	api := NewAPIGroup(app, idp, ledger)
	api.Get("/audit", func(c fiber.Ctx) error {
		return c.JSON(fiber.Map{"items": listAuditItems(c, ledger)})
	})
	registerAuditVerifyRoute(api, ledger)

	tok, _ := idp.Issue(auth.Principal{
		ID: "usr_admin", Kind: auth.KindHuman, Workspaces: []string{"ws_default"},
		Flags: []string{"agent.admin.console"}, ExpiresAt: time.Now().Add(time.Hour),
	})

	get := func(path string) (int, map[string]any) {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Authorization", "Bearer "+tok)
		resp, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		var out map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&out)
		return resp.StatusCode, out
	}

	// Verify intact chain
	st, v := get("/api/v1/audit/verify")
	if st != http.StatusOK || v["ok"] != true || v["checked"].(float64) != 2 || v["broken_at"].(float64) != -1 {
		t.Fatalf("expected valid chain, got %d %+v", st, v)
	}

	// Enriched fields + filters (outcome, action, until)
	st, res := get("/api/v1/audit?outcome=deny&action=approval")
	if st != http.StatusOK {
		t.Fatalf("audit status = %d", st)
	}
	items := res["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("expected 1 filtered item, got %+v", items)
	}
	row := items[0].(map[string]any)
	if row["approval_id"] != "apr_01" || row["row_hash"] == "" || len(row["authority_chain"].([]any)) != 2 {
		t.Fatalf("missing enriched fields: %+v", row)
	}

	st, untilRes := get("/api/v1/audit?until=2026-12-26T01:05:00Z")
	if st != http.StatusOK || len(untilRes["items"].([]any)) != 1 {
		t.Fatalf("expected 1 item before until, got %d %+v", st, untilRes)
	}

	// Tamper row 1 and verify detection
	ledger.rows[1].Event.Action = "tampered.action"
	st, v = get("/api/v1/audit/verify")
	if st != http.StatusOK || v["ok"] != false || v["broken_at"].(float64) != 1 || v["broken_id"] != "aud_2" {
		t.Fatalf("expected broken chain at index 1, got %d %+v", st, v)
	}
}
