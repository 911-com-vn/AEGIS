package main

import (
	"context"
	"database/sql"
	"log"

	"github.com/aegis/aegis/internal/router"
	"github.com/aegis/aegis/internal/workspace"
)

// wireWorkspaces connects the persistent Postgres workspace registry (0032)
// when AEGIS_PG_DSN is configured, falling back to memory otherwise.
func wireWorkspaces(ctx context.Context, dsn string, sharedDB *sql.DB) func() {
	if dsn == "" && sharedDB == nil {
		log.Printf("gatewayd: WARNING AEGIS_PG_DSN is unset - workspaces are in-memory only")
		return func() {}
	}
	var st *workspace.PostgresStore
	var err error
	if sharedDB != nil {
		st = workspace.NewPostgresStoreWithDB(sharedDB)
	} else {
		st, err = workspace.NewPostgresStore(ctx, dsn)
	}
	if err != nil {
		log.Fatalf("gatewayd: AEGIS_PG_DSN is set but workspaces pg store failed to open: %v", err)
	}
	router.SetAdminWorkspaceStore(st)
	log.Printf("gatewayd: workspaces (0032) wired -> postgres")
	return func() { _ = st.Close() }
}
