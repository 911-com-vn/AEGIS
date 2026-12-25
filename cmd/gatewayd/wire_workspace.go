package main

import (
	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/factory/workitem"
	"github.com/aegis/aegis/internal/queue"
	"github.com/aegis/aegis/internal/router"
	"github.com/aegis/aegis/internal/workspace/routeadapter"
	"github.com/aegis/aegis/internal/workspace/security"
	"github.com/jackc/pgx/v5/pgxpool"
)

// wireWorkspace builds F21 workspace business systems.
func wireWorkspace(pool *pgxpool.Pool, workItemSvc *workitem.Service, ledger audit.Ledger,
	wiEnq queue.Enqueuer) *router.F21Deps {
	// ---- F21: Workspace Business Systems ----
	var f21Deps *router.F21Deps
	if backend := routeadapter.New(pool); backend != nil {
		if workItemSvc != nil {
			backend.AttachSecurity(security.Config{
				Store: backend.SecurityStore, Enqueuer: wiEnq,
				WorkItems: workItemSvc, Ledger: ledger,
			})
		}
		deps := router.F21DepsFromBackend(backend)
		deps.Ledger = ledger
		f21Deps = &deps
	}
	return f21Deps
}
