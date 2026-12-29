package router

import (
	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/auth"
	"github.com/gofiber/fiber/v3"
)

// APIPrefix is the single authenticated HTTP surface (R1): every path under it
// requires a bearer token and is recorded in the audit ledger.
const APIPrefix = "/api/v1"

// NewAPIGroup returns THE /api/v1 group. It is created once per app and handed
// to every Register*Routes function, so the whole surface shares one middleware
// chain: bearer auth (R1), audit recording (N5/R3), then workspace attribution
// and the closed list of what a service account may call.
//
// One group instead of one per feature, because:
//   - In Fiber v3 the middlewares of every group registered BEFORE the matching
//     route run for that route. Twelve /api/v1 groups therefore authenticated
//     each request up to twelve times and appended up to twelve identical audit
//     rows for it. One group makes the chain run exactly once.
//   - A sub-group with an empty prefix does NOT isolate middleware: it applies
//     to every route registered afterwards on the parent group. Two different
//     chains cannot coexist on one group, hence the single uniform chain.
//
// Ordering trap (P0-C1): the middlewares are handed to app.Group, so they cover
// every route registered on the returned router. A Router.Use added after a
// concrete route does not run for that route, so per-function middlewares
// (WeakETag, slow-RPC ring) must be registered before that function's routes.
func NewAPIGroup(app *fiber.App, idp auth.IdentityProvider, ledger audit.Ledger) fiber.Router {
	return app.Group(APIPrefix, auth.RequireBearerHandler(idp), audit.RecordMiddlewareFor(ledger, authorityChain), factoryAuditWorkspace, requireServiceAccountScope, requireResourceAllowed)
}
