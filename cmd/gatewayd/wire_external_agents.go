package main

import (
	"os"

	"github.com/aegis/aegis/internal/factory/externalagent"
	"github.com/aegis/aegis/internal/router"
	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5/pgxpool"
)

// registerExternalAgents mounts BYOA External Agents (DF-11..DF-13) backed by
// PostgreSQL migration 0077 tables when pool is non-nil.
// Disabled by default; set AEGIS_EXTERNAL_AGENTS_ENABLED=1 to admit new runs
// and AEGIS_EXTERNAL_AGENTS_DRAIN_WHILE_DISABLED=1 to drain existing tasks.
func registerExternalAgents(api fiber.Router, pool *pgxpool.Pool) *externalagent.Service {
	flags := externalagent.RuntimeFlags{
		Enabled:            os.Getenv("AEGIS_EXTERNAL_AGENTS_ENABLED") == "1",
		DrainWhileDisabled: os.Getenv("AEGIS_EXTERNAL_AGENTS_DRAIN_WHILE_DISABLED") == "1",
	}
	var store externalagent.Store
	if pool != nil {
		store = externalagent.NewPostgresStore(pool)
	}
	svc := externalagent.NewServiceWithStore(flags, store)
	router.RegisterExternalAgentRoutes(api, svc)
	return svc
}
