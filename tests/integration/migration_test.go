//go:build integration

package integration

import (
    "context"
    "os"
    "testing"

    "github.com/jackc/pgx/v5"
)

func TestCapabilitiesAppendOnly(t *testing.T) {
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
    defer db.Close(ctx)

    // Seed a row.
    var id int64
    err = db.QueryRow(ctx, `INSERT INTO capabilities (
        token_id, issuer_id, issuer_kind, workspace_id, subject_id, subject_kind,
        scope, risk_class, depth, max_depth, authority_chain, expires_at
    ) VALUES ($1,$2,$3,$4,$5,$6,$7::jsonb,$8,$9,$10,$11::jsonb, now() + interval '1 hour')
    RETURNING id`,
        "cap_test_001", "usr_test", "human", "ws_test", "agt_test", "agent",
        `["git.push"]`, "write.shared", 0, 3,
        `["usr_test"]`,
    ).Scan(&id)
    if err != nil {
        t.Fatalf("insert: %v", err)
    }

    // UPDATE must fail (append-only).
    _, err = db.Exec(ctx, "UPDATE capabilities SET risk_class='read' WHERE id=$1", id)
    if err == nil {
        t.Error("UPDATE on capabilities: expected error, got nil")
    }

    // DELETE must fail.
    _, err = db.Exec(ctx, "DELETE FROM capabilities WHERE id=$1", id)
    if err == nil {
        t.Error("DELETE on capabilities: expected error, got nil")
    }

    // Row is still there.
    var n int
    _ = db.QueryRow(ctx, "SELECT count(*) FROM capabilities WHERE id=$1", id).Scan(&n)
    if n != 1 {
        t.Errorf("expected 1 row, got %d", n)
    }
}