package main

import (
	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/memory"
	"github.com/aegis/aegis/internal/router"
	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5/pgxpool"
)

// registerMemoryRoutes mounts Wave Mem-1 & Mem-2 endpoints backed by Postgres
// when pool != nil, or an in-memory fallback in standalone mode.
func registerMemoryRoutes(api fiber.Router, pool *pgxpool.Pool, ledger audit.Ledger) {
	if api == nil {
		return
	}
	var st memory.Store
	if pool != nil {
		st = memory.NewPostgresStore(pool)
	} else {
		st = memory.NewMemoryFallbackStore()
	}
	router.RegisterMemoryControlPlaneRoutes(api, st, ledger)
}
