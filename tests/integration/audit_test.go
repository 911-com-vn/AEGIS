package integration

import (
	"context"
	"database/sql"
	"os"
	"strings"
	"testing"

	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/auth"
)

func TestAuditAppendAndReplay(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test")
	}
	pgURL := os.Getenv("AEGIS_PG_DSN")
	if pgURL == "" {
		t.Skip("AEGIS_PG_DSN not set")
	}
	a, err := audit.NewPostgresLedger(context.Background(), pgURL)
	if err != nil {
		t.Fatalf("NewPostgresLedger: %v", err)
	}
	defer a.Close()

	ev := audit.Event{
		TenantID:       "tnt_t",
		DeptID:         "dpt_t",
		WorkspaceID:    "ws_t",
		Principal:      auth.Principal{ID: "usr_t", Kind: auth.KindHuman},
		AuthorityChain: []string{"usr_t"},
		Action:         "test.event",
		Outcome:        "ok",
	}
	seq, err := a.Append(context.Background(), ev)
	if err != nil {
		t.Fatalf("Append: %v", err)
	}
	if seq < 1 {
		t.Errorf("seq: got %d", seq)
	}
}

// TestAuditRejectsUpdate verifies the S6 invariant (append-only): an
// UPDATE against audit_ledger must be rejected by the
// audit_ledger_no_update trigger, and a DELETE must be rejected by the
// audit_ledger_no_delete trigger. Spec §20.4 S6.
//
// Requires AEGIS_PG_DSN to point at a database with migration 0005
// (db/migrations/0005_audit_ledger.sql) applied. The migration installs
// the trigger that raises 'audit_ledger is append-only; UPDATE/DELETE
// forbidden'.
func TestAuditRejectsUpdate(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test")
	}
	pgURL := os.Getenv("AEGIS_PG_DSN")
	if pgURL == "" {
		t.Skip("AEGIS_PG_DSN not set")
	}

	// Open a raw sql.DB so we can attempt UPDATE/DELETE directly. The
	// Append-only contract lives in the database (trigger), so we test it
	// at that layer — bypassing the audit.Ledger interface is intentional.
	db, err := sql.Open("pgx", pgURL)
	if err != nil {
		t.Fatalf("sql.Open: %v", err)
	}
	defer db.Close()
	if err := db.PingContext(context.Background()); err != nil {
		t.Fatalf("ping: %v", err)
	}

	// Seed one row so there's something to attempt to mutate.
	ledger, err := audit.NewPostgresLedger(context.Background(), pgURL)
	if err != nil {
		t.Fatalf("NewPostgresLedger: %v", err)
	}
	defer ledger.Close()

	seq, err := ledger.Append(context.Background(), audit.Event{
		TenantID:       "tnt_s6",
		WorkspaceID:    "ws_s6",
		Principal:      auth.Principal{ID: "usr_s6", Kind: auth.KindHuman},
		AuthorityChain: []string{"usr_s6"},
		Action:         "test.s6.seed",
		Outcome:        "ok",
	})
	if err != nil {
		t.Fatalf("seed Append: %v", err)
	}
	if seq < 1 {
		t.Fatalf("seed seq: got %d", seq)
	}

	// 1. UPDATE must be rejected by the trigger.
	_, err = db.ExecContext(context.Background(),
		"UPDATE audit_ledger SET action = 'tampered' WHERE ledger_seq = $1", seq)
	if err == nil {
		t.Errorf("UPDATE on audit_ledger: expected error from trigger, got nil")
	} else if !strings.Contains(err.Error(), "audit_ledger is append-only") {
		t.Errorf("UPDATE on audit_ledger: unexpected error: %v", err)
	}

	// 2. DELETE must be rejected by the trigger.
	_, err = db.ExecContext(context.Background(),
		"DELETE FROM audit_ledger WHERE ledger_seq = $1", seq)
	if err == nil {
		t.Errorf("DELETE on audit_ledger: expected error from trigger, got nil")
	} else if !strings.Contains(err.Error(), "audit_ledger is append-only") {
		t.Errorf("DELETE on audit_ledger: unexpected error: %v", err)
	}

	// 3. The seeded row must still exist (and be untouched).
	var action string
	if err := db.QueryRowContext(context.Background(),
		"SELECT action FROM audit_ledger WHERE ledger_seq = $1", seq,
	).Scan(&action); err != nil {
		t.Fatalf("re-SELECT after rejection: %v", err)
	}
	if action != "test.s6.seed" {
		t.Errorf("row was mutated: action=%q want %q", action, "test.s6.seed")
	}
}
