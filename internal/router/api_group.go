package router

import (
	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/auth"
	"github.com/gofiber/fiber/v3"
)

// APIPrefix is the single authenticated HTTP surface (R1): every path under it
// requires a bearer token and is recorded in the audit ledger.
const APIPrefix = "/api/v1"

// newAPIGroup returns the /api/v1 group carrying the mandatory middleware
// chain: bearer auth (R1), then audit recording (N5/R3).
//
// The middlewares are handed to app.Group so they cover every route registered
// on the returned router. In Fiber v3 a middleware attached with Router.Use
// after a concrete route does not run for that route — that is the P0-C1
// ordering trap documented in http_router.go.
//
// Every /api/v1 registration in this package MUST go through this helper or
// newWorkspaceAPIGroup. The chain used to be re-typed at twelve call sites and
// had already drifted: system_wiring mounted auth only, which left
// /api/v1/system/* unaudited.
func newAPIGroup(app *fiber.App, idp auth.IdentityProvider, ledger audit.Ledger) fiber.Router {
	return app.Group(APIPrefix, auth.RequireBearerHandler(idp), audit.RecordMiddlewareFor(ledger))
}

// newWorkspaceAPIGroup is newAPIGroup plus workspace attribution: it stamps
// audit.workspace_id from the caller's first workspace so audit rows for routes
// that carry no workspace in their path stay attributable.
//
// Scope note: auditWorkspaceID prefers the Locals value over a ws_id path
// param, and no /api/v1 route currently declares :ws_id — so this attribution
// never overrides a path workspace today. Keep it that way, or make
// auditWorkspaceID prefer the param before applying this to more routes.
func newWorkspaceAPIGroup(app *fiber.App, idp auth.IdentityProvider, ledger audit.Ledger) fiber.Router {
	return app.Group(APIPrefix, auth.RequireBearerHandler(idp), audit.RecordMiddlewareFor(ledger), factoryAuditWorkspace)
}
