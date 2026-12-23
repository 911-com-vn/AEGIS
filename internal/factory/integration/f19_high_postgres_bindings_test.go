package integration

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

// F19-F4 production wiring: connection-bound webhooks must resolve only active
// workspace grants + active org connections, never leak or attribute ambiguous
// bindings to one workspace.

func f19HighBindingsPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("AEGIS_TEST_PG"))
	if dsn == "" {
		dsn = strings.TrimSpace(os.Getenv("AEGIS_PG_DSN"))
	}
	if dsn == "" {
		t.Skip("no PostgreSQL; set AEGIS_TEST_PG or AEGIS_PG_DSN")
	}
	pool, err := pgxpool.New(context.Background(), dsn)
	if err != nil {
		t.Fatalf("pgxpool.New: %v", err)
	}
	t.Cleanup(pool.Close)
	return pool
}

func TestF19HighPostgresWebhookBindings(t *testing.T) {
	pool := f19HighBindingsPool(t)
	ctx := context.Background()
	connA := "conn_f19_high_a"
	connDisabled := "conn_f19_high_off"
	connAmbig := "conn_f19_high_amb"
	wsA := "ws_f19_high_bind_a"
	wsB := "ws_f19_high_bind_b"

	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, "DELETE FROM workspace_connections WHERE connection_id IN ($1,$2,$3)", connA, connDisabled, connAmbig)
		_, _ = pool.Exec(ctx, "DELETE FROM org_connections WHERE id IN ($1,$2,$3)", connA, connDisabled, connAmbig)
	})
	insertConn := func(id, provider, status string) {
		t.Helper()
		_, err := pool.Exec(ctx,
			`INSERT INTO org_connections (id, tenant_id, provider, display_name, auth_kind, secret_ref, status, created_by)
			 VALUES ($1, 'tenant_f19_high', $2, 'test', 'webhook_secret', 'env:GITHUB_WEBHOOK_SECRET', $3, 'usr_test')`,
			id, provider, status)
		if err != nil {
			t.Fatalf("insert org_connections: %v", err)
		}
	}
	insertGrant := func(id, connID, ws, alias string, enabled bool) {
		t.Helper()
		_, err := pool.Exec(ctx,
			`INSERT INTO workspace_connections (id, workspace_id, connection_id, alias, enabled, granted_by)
			 VALUES ($1, $2, $3, $4, $5, 'usr_test')`,
			id, ws, connID, alias, enabled)
		if err != nil {
			t.Fatalf("insert workspace_connections: %v", err)
		}
	}
	insertConn(connA, "github", "active")
	insertGrant("wconn_f19_high_a", connA, wsA, "gh_main", true)
	insertConn(connDisabled, "github", "revoked")
	insertGrant("wconn_f19_high_off", connDisabled, wsA, "gh_off", true)
	insertConn(connAmbig, "github", "active")
	insertGrant("wconn_f19_high_amb1", connAmbig, wsA, "gh_amb1", true)
	insertGrant("wconn_f19_high_amb2", connAmbig, wsB, "gh_amb2", true)

	store := NewPostgresWebhookBindingStore(pool)
	b, err := store.GetByConnection(ctx, connA)
	if err != nil {
		t.Fatalf("GetByConnection: %v", err)
	}
	if b.WorkspaceID != wsA || b.Source != "github" || b.SecretName != "GITHUB_WEBHOOK_SECRET" || !b.Enabled {
		t.Fatalf("unexpected binding: %+v", b)
	}
	if _, err := store.GetByConnection(ctx, connDisabled); err != ErrBindingNotFound {
		t.Fatalf("revoked connection: got %v, want ErrBindingNotFound", err)
	}
	if _, err := store.GetByConnection(ctx, connAmbig); err != ErrBindingNotFound {
		t.Fatalf("ambiguous connection: got %v, want ErrBindingNotFound", err)
	}
	list, err := store.ListBySource(ctx, "github")
	if err != nil {
		t.Fatalf("ListBySource: %v", err)
	}
	var foundA, foundRevoked bool
	for _, item := range list {
		if item.ConnectionID == connA && item.WorkspaceID == wsA {
			foundA = true
		}
		if item.ConnectionID == connDisabled {
			foundRevoked = true
		}
	}
	if !foundA || foundRevoked {
		t.Fatalf("ListBySource: active=%v revoked=%v", foundA, foundRevoked)
	}
}
