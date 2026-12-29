package main

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	gateway "github.com/aegis/aegis/cmd/gateway"
	"github.com/aegis/aegis/internal/agentfs"
	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/router"
)

// registerAgentFS mounts AG-09 shared Postgres file store routes and MCP tools.
func registerAgentFS(app *gateway.App, pool *pgxpool.Pool, ledger audit.Ledger) {
	if app == nil || pool == nil {
		return
	}
	deps := router.AgentFSDeps{
		Store:  agentfs.New(pool),
		Ledger: ledger,
		WorkItemLookup: func(ctx context.Context, workspaceID, workItemID string) (string, bool, error) {
			var factoryID string
			err := pool.QueryRow(ctx, `SELECT factory_id FROM work_items WHERE id = $1 AND workspace_id = $2`, workItemID, workspaceID).Scan(&factoryID)
			if errors.Is(err, pgx.ErrNoRows) {
				return "", false, nil
			}
			if err != nil {
				return "", false, err
			}
			return factoryID, true, nil
		},
	}
	router.RegisterAgentFSRoutes(app.API, deps)
	router.RegisterAgentFSMCPTools(app.MCPRegistry, deps)
}
