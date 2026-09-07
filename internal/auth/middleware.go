// Fiber middleware for OIDC bearer auth + RBAC helpers.
package auth

import (
	"strings"

	"github.com/gofiber/fiber/v3"
)

// RequireBearer is Fiber middleware that validates the Authorization: Bearer
// header against the given IdentityProvider and stores the resulting
// Principal in the request context. allowlist is a list of origins allowed
// to make CORS preflight requests (used by F3 Task 14).
func RequireBearer(router fiber.Router, idp IdentityProvider, allowlist []string) {
	_ = allowlist // wired in Task 14 (CORS); accepted now so RegisterRoutes signature is stable
	router.Use(func(c fiber.Ctx) error {
		auth := c.Get("Authorization")
		if !strings.HasPrefix(auth, "Bearer ") {
			return c.Status(fiber.StatusUnauthorized).SendString(`{"error":"missing bearer token"}`)
		}
		raw := strings.TrimPrefix(auth, "Bearer ")
		p, err := idp.Verify(c.Context(), raw)
		if err != nil {
			return c.Status(fiber.StatusUnauthorized).SendString(`{"error":"invalid token"}`)
		}
		c.Locals(principalKey, p)
		return c.Next()
	})
}
