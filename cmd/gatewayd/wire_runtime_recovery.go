package main

import (
	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/factory/workitem"
	"github.com/aegis/aegis/internal/router"
	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5/pgxpool"
)

func registerRuntimeRecoveryRoutes(api fiber.Router, pool *pgxpool.Pool, ledger audit.Ledger) {
	if api == nil {
		return
	}
	var lookup router.WorkItemLookup
	if pool != nil {
		lookup = workitem.NewPostgresStore(pool)
	}
	router.RegisterRuntimeRecoveryRoutesWithLookup(api, lookup, workitem.NewDependencyGraph(), ledger)
}
