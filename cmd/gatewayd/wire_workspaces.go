package main

import (
	"context"
	"log"

	"github.com/aegis/aegis/internal/router"
	"github.com/aegis/aegis/internal/workspace"
)

// wireWorkspaces connects the persistent Postgres workspace registry (0032)
// when AEGIS_PG_DSN is configured, falling back to memory otherwise.
func wireWorkspaces(ctx context.Context, dsn string) func() {
	if dsn == "" {
		log.Printf("gatewayd: WARNING AEGIS_PG_DSN is unset - workspaces are in-memory only")
		return func() {}
	}
	st, err := workspace.NewPostgresStore(ctx, dsn)
	if err != nil {
		log.Printf("gatewayd: WARNING workspaces pg store unavailable (%v) - falling back to memory", err)
		return func() {}
	}
	router.SetAdminWorkspaceStore(st)
	log.Printf("gatewayd: workspaces (0032) wired -> postgres")
	return func() { _ = st.Close() }
}
