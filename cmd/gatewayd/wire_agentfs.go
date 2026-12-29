package main

import (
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
	}
	router.RegisterAgentFSRoutes(app.API, deps)
	router.RegisterAgentFSMCPTools(app.MCPRegistry, deps)
}
