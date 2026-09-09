// Fiber middleware for OIDC bearer auth + RBAC helpers.
//
// P0-C1 fix: principalKey + PrincipalFrom live in identity.go (so
// the admin gate can read the verified principal without re-parsing
// the bearer). This file only adds the parameterized handler form
// so the gateway boot can pass middlewares into app.Group(prefix, ...)
// BEFORE any route is registered.

package auth

import (
	"strings"

	"github.com/gofiber/fiber/v3"
)

// RequireBearerHandler returns a Fiber handler that validates the
// Authorization: Bearer header against idp and stores the resulting
// Principal in the request context. Returns 401 on missing/invalid
// token. Use as a middleware function on a Fiber group:
//   api := app.Group("/api/v1", auth.RequireBearerHandler(idp), audit.RecordMiddlewareFor(l))
func RequireBearerHandler(idp IdentityProvider) fiber.Handler {
	return func(c fiber.Ctx) error {
		authz := c.Get("Authorization")
		if !strings.HasPrefix(authz, "Bearer ") {
			return c.Status(fiber.StatusUnauthorized).SendString(`{"error":"missing bearer token"}`)
		}
		raw := strings.TrimPrefix(authz, "Bearer ")
		_ = raw
		p, err := idp.Verify(c.Context(), raw)
		if err != nil {
			return c.Status(fiber.StatusUnauthorized).SendString(`{"error":"invalid token"}`)
		}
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

