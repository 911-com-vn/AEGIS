package main

import (
	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/factory/workitem"
	"github.com/aegis/aegis/internal/router"
	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5/pgxpool"
)

// registerWorkItemWatchdogRoutes mounts GET/PUT/DELETE /api/v1/work-items/:id/watchdog
// when Postgres is configured (Paperclip Wave 2).
func registerWorkItemWatchdogRoutes(api fiber.Router, pool *pgxpool.Pool, ledger audit.Ledger) {
	if api == nil || pool == nil {
		return
	}
	router.RegisterWorkItemWatchdogRoutes(
		api,
		workitem.NewPostgresStore(pool),
		workitem.NewPostgresWatchdogStore(pool),
		ledger,
	)
}
