package main

import (
	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/router"
	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5/pgxpool"
)

// registerFactoryQualityRoutes mounts the 6 Software Factory quality & governance
// endpoints (PR Evidence Cards, Risk Sorter log, 5-Metric Scoreboard, 10-Job
// Private Model Race, and 4-Step Post-Merge Watcher Ladder).
func registerFactoryQualityRoutes(api fiber.Router, pool *pgxpool.Pool, ledger audit.Ledger) {
	if api == nil || pool == nil {
		return
	}
	router.RegisterFactoryQualityRoutes(api, pool, ledger)
}
