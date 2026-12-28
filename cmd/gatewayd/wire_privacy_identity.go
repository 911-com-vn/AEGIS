package main

import (
	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/factory/workitem"
	"github.com/aegis/aegis/internal/router"
	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5/pgxpool"
)

// registerPrivacyIdentityRoutes mounts Private Work Item ACL and Per-Person
// GitHub Identity Broker endpoints (Paperclip Wave 6 #1-#3).
func registerPrivacyIdentityRoutes(api fiber.Router, pool *pgxpool.Pool, ledger audit.Ledger) {
	if api == nil {
		return
	}
	var lookup router.WorkItemLookup
	if pool != nil {
		lookup = workitem.NewPostgresStore(pool)
	}
	router.RegisterPrivacyIdentityRoutes(api, lookup, router.NewPrivacyIdentityStore(), ledger)
}
