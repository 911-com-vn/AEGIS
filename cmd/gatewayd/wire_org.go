package main

import (
	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/org"
	"github.com/aegis/aegis/internal/router"
	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5/pgxpool"
)

// registerOrgRoutes mounts Paperclip-inspired Organization Management &
// Authorization endpoints (Wave Org-1..3) backed by Postgres when pool != nil,
// or an in-memory store in standalone mode.
func registerOrgRoutes(api fiber.Router, pool *pgxpool.Pool, ledger audit.Ledger) {
	if api == nil {
		return
	}
	var st org.Store
	var gSt org.GrantsStore
	var hSt org.HierarchyInviteStore
	if pool != nil {
		st = org.NewPostgresStore(pool)
		gSt = org.NewPostgresGrantsStore(pool)
		hSt = org.NewPostgresHierarchyStore(pool)
	} else {
		st = org.NewMemoryStore()
		gSt = org.NewMemoryGrantsStore()
		hSt = org.NewMemoryHierarchyStore()
	}
	router.RegisterOrgMembersAndTeamsRoutes(api, st, ledger)
	router.RegisterOrgGrantsRoutes(api, gSt, st, ledger)
	router.RegisterOrgHierarchyAndInviteRoutes(api, hSt, st, ledger)
}
