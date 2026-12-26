// Fiber middleware for OIDC bearer auth + RBAC helpers.
//
// P0-C1 fix: principalKey + PrincipalFrom live in identity.go (so
// the admin gate can read the verified principal without re-parsing
// the bearer). This file only adds the parameterized handler form
// so the gateway boot can pass middlewares into app.Group(prefix, ...)
// BEFORE any route is registered.

package auth

import (
	"context"
	"strings"
	"sync/atomic"

	"github.com/gofiber/fiber/v3"
)

// AuthEventHook receives real authentication outcomes (missing/invalid/verified)
// so gatewayd can persist them into auth_event_journal without coupling auth
// middleware to Postgres.
type AuthEventHook func(ctx context.Context, eventType, principalID, outcome, reason string)

var authEventHook atomic.Value // stores AuthEventHook

// SetAuthEventHook registers a global hook for authentication events.
func SetAuthEventHook(fn AuthEventHook) {
	if fn == nil {
		authEventHook.Store(AuthEventHook(nil))
		return
	}
	authEventHook.Store(fn)
}

func emitAuthEvent(ctx context.Context, eventType, principalID, outcome, reason string) {
	v := authEventHook.Load()
	if v == nil {
		return
	}
	if fn, ok := v.(AuthEventHook); ok && fn != nil {
		fn(ctx, eventType, principalID, outcome, reason)
	}
}

// RequireBearerHandler returns a Fiber handler that validates the
// Authorization: Bearer header against idp and stores the resulting
// Principal in the request context. Returns 401 on missing/invalid
// token. Use as a middleware function on a Fiber group:
//   api := app.Group("/api/v1", auth.RequireBearerHandler(idp), audit.RecordMiddlewareFor(l))
//
// The token is ALSO accepted from an `access_token` query parameter when
// the Authorization header is absent: browser EventSource cannot set
// headers, so the admin console's live SSE streams pass the bearer in the
// query string. The header always wins when present.
func RequireBearerHandler(idp IdentityProvider) fiber.Handler {
	return func(c fiber.Ctx) error {
		authz := c.Get("Authorization")
		var raw string
		if strings.HasPrefix(authz, "Bearer ") {
			raw = strings.TrimPrefix(authz, "Bearer ")
		} else if qp := c.Query("access_token"); qp != "" {
			raw = qp
		}
		if raw == "" {
			emitAuthEvent(c.Context(), "auth.missing_token", "", "denied", c.Method()+" "+c.Path())
			return c.Status(fiber.StatusUnauthorized).SendString(`{"error":"missing bearer token"}`)
		}
		p, err := idp.Verify(c.Context(), raw)
		if err != nil {
			emitAuthEvent(c.Context(), "auth.invalid_token", "", "denied", c.Method()+" "+c.Path())
			return c.Status(fiber.StatusUnauthorized).SendString(`{"error":"invalid token"}`)
		}
		emitAuthEvent(c.Context(), "auth.verified", p.ID, "ok", c.Method()+" "+c.Path())
		c.Locals(principalKey, p)
		return c.Next()
	}
}

// RequireBearer is the legacy form kept for backward compatibility
// with prior callers (tests, scripts). New code should use
// RequireBearerHandler(idp) and register the returned handler on a
// group BEFORE any route is registered.
func RequireBearer(router fiber.Router, idp IdentityProvider, allowlist []string) {
	_ = allowlist // wired in Task 14 (CORS); accepted now so RegisterRoutes signature is stable
	router.Use(RequireBearerHandler(idp))
}

