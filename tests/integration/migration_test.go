//go:build integration

package integration

import (
	"context"
	"os"
	"testing"

	"github.com/jackc/pgx/v5"
)

// Mutable-vs-immutable contract of the migrated schema.
//
// This file previously asserted TestCapabilitiesAppendOnly — that UPDATE and
// DELETE on `capabilities` must FAIL. That contract was deliberately reversed
// by db/migrations/0008_drop_immutable_triggers.sql, which dropped the
// BEFORE UPDATE/DELETE triggers on `capabilities` and `approvals` because they
// made capability revocation and approval-decision persistence PHYSICALLY
// IMPOSSIBLE ("the immutable invariant is correct ONLY for the audit ledger,
// which is the chain of trust itself").
//
// The stale assertions survived because they were gated twice over —
// `//go:build integration` and a required AEGIS_PG_DSN — so they never ran and
// never failed. With both gates open they fail immediately:
//
//	UPDATE on capabilities: expected error, got nil
//	DELETE on capabilities: expected error, got nil
//	expected 1 row, got 0
//
// This file now asserts the CURRENT contract, in both directions, so the 0008
// decision is guarded instead of contradicted.

func requireDSN(t *testing.T) (context.Context, *pgx.Conn) {
	t.Helper()
	if testing.Short() {
		t.Skip("integration test")
	}
	dsn := os.Getenv("AEGIS_PG_DSN")
	if dsn == "" {
		t.Skip("AEGIS_PG_DSN not set")
	}
	ctx := context.Background()
	db, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("pgx.Connect: %v", err)
	}
	t.Cleanup(func() { _ = db.Close(ctx) })
	return ctx, db
}

// capabilities MUST be mutable: revocation is a write. Migration 0008 exists
// precisely so this works.
func TestCapabilitiesAreMutable(t *testing.T) {
	ctx, db := requireDSN(t)

	var id int64
	err := db.QueryRow(ctx, `INSERT INTO capabilities (
		token_id, issuer_id, issuer_kind, workspace_id, subject_id, subject_kind,
		scope, risk_class, depth, max_depth, authority_chain, expires_at
	) VALUES ($1,$2,$3,$4,$5,$6,$7::jsonb,$8,$9,$10,$11::jsonb, now() + interval '1 hour')
	RETURNING id`,
		"cap_revoke_001", "usr_test", "human", "ws_test", "agt_test", "agent",
		`["git.push"]`, "write.shared", 0, 3, `["usr_test"]`,
	).Scan(&id)
	if err != nil {
		t.Fatalf("insert: %v", err)
	}
	t.Cleanup(func() { _, _ = db.Exec(ctx, "DELETE FROM capabilities WHERE id=$1", id) })

	// Revocation is exactly the UPDATE the dropped trigger used to block.
	if _, err := db.Exec(ctx, "UPDATE capabilities SET revoked = TRUE WHERE id=$1", id); err != nil {
		t.Fatalf("revoking a capability must succeed (0008 dropped the trigger for this): %v", err)
	}
	var revoked bool
	if err := db.QueryRow(ctx, "SELECT revoked FROM capabilities WHERE id=$1", id).Scan(&revoked); err != nil {
		t.Fatalf("read back: %v", err)
	}
	if !revoked {
		t.Error("revoked did not persist")
	}
}

// approvals MUST be mutable: a decision is a state transition.
func TestApprovalsAreMutable(t *testing.T) {
	ctx, db := requireDSN(t)

	var id int64
	err := db.QueryRow(ctx, `INSERT INTO approvals (
		approval_id, task_id, run_id, principal_id, workspace_id,
		action, risk_class, payload, state, expires_at
	) VALUES ($1,$2,$3,$4,$5,$6,$7,$8::jsonb,'pending', now() + interval '1 hour')
	RETURNING id`,
		"apr_mut_001", "tsk_1", "run_1", "usr_requester", "ws_test",
		"deploy", "write.shared", `{"k":"v"}`,
	).Scan(&id)
	if err != nil {
		t.Fatalf("insert: %v", err)
	}
	t.Cleanup(func() { _, _ = db.Exec(ctx, "DELETE FROM approvals WHERE id=$1", id) })

	if _, err := db.Exec(ctx,
		"UPDATE approvals SET state='approved', decision_by=$2, decision_at=now() WHERE id=$1",
		id, "usr_decider"); err != nil {
		t.Fatalf("persisting a decision must succeed (0008 dropped the trigger for this): %v", err)
	}
	var state string
	if err := db.QueryRow(ctx, "SELECT state FROM approvals WHERE id=$1", id).Scan(&state); err != nil {
		t.Fatalf("read back: %v", err)
	}
	if state != "approved" {
		t.Errorf("state=%q want approved", state)
	}
}

// The audit ledger is the one table where the immutable invariant IS correct —
// it is the chain of trust, and 0008 explicitly left its triggers in place.
// This is the assertion the deleted test should have made all along.
func TestAuditLedgerIsAppendOnly(t *testing.T) {
	ctx, db := requireDSN(t)

	var seq int64
	err := db.QueryRow(ctx, `INSERT INTO audit_ledger (
		occurred_at, tenant_id, workspace_id, principal_id, authority_chain,
		action, outcome, prev_hash, row_hash
	) VALUES (now(), 'tnt_test', 'ws_test', 'usr_test', '[]'::jsonb,
	          'test.append_only', 'ok', decode('aa','hex'), decode('bb','hex'))
	RETURNING ledger_seq`).Scan(&seq)
	if err != nil {
		t.Fatalf("insert: %v", err)
	}
	t.Cleanup(func() {
		// Deleting requires dropping the trigger; leave the row, it is harmless
		// test noise in a throwaway database.
		_, _ = db.Exec(ctx, "SELECT 1")
	})

	if _, err := db.Exec(ctx, "UPDATE audit_ledger SET outcome='denied' WHERE ledger_seq=$1", seq); err == nil {
		t.Error("UPDATE on audit_ledger succeeded; the append-only trigger is missing")
	}
	if _, err := db.Exec(ctx, "DELETE FROM audit_ledger WHERE ledger_seq=$1", seq); err == nil {
		t.Error("DELETE on audit_ledger succeeded; the append-only trigger is missing")
	}
	// Rolled back so a regression cannot wipe the ledger of a shared test DB.
	tx, err := db.Begin(ctx)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, "TRUNCATE audit_ledger"); err == nil {
		t.Error("TRUNCATE on audit_ledger succeeded; migration 0033 is missing")
	}
}
