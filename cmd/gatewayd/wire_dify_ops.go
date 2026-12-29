package main

import (
	"github.com/aegis/aegis/internal/router"
	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5/pgxpool"
)

// registerDifyOps mounts DF-20 (4-rubric eval), DF-21 (canonical trace outbox),
// DF-23 (HITL forms + pure IM directory planner), and DF-24 (condition normalizer).
func registerDifyOps(api fiber.Router, pool *pgxpool.Pool) {
	router.RegisterDifyEvalTraceHITLRoutes(api, pool)
}
