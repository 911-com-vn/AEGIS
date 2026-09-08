// Package authz contains authorization middleware for the AEGIS Gateway.
// F5b: RequireAdminFlag enforces the `agent.admin.console` JWT claim on
// any path mounted under the Admin Console SPA. 401 on missing/malformed
// bearer; 403 on valid token whose claims lack the flag.
package authz

import (
	"encoding/base64"
	"encoding/json"
	"strings"

	"github.com/gofiber/fiber/v3"
)

// AdminFlag is the JWT claim required to access the Admin Console.
// Per F5b design D2, the flag is carried in the ID-token issued by F3
// IdentityProvider.
const AdminFlag = "agent.admin.console"

// RequireAdminFlag is a Fiber middleware. It inspects
// `Authorization: Bearer <jwt>`; returns 401 on missing/malformed bearer
// or undecodable claims; 403 when the token is valid but lacks the flag;
// c.Next() when the flag is present.
func RequireAdminFlag(c fiber.Ctx) error {
	h := c.Get("Authorization")
	if !strings.HasPrefix(h, "Bearer ") {
		return c.Status(fiber.StatusUnauthorized).
			JSON(fiber.Map{"error": "missing bearer"})
	}
	parts := strings.Split(strings.TrimPrefix(h, "Bearer "), ".")
	if len(parts) != 3 {
		return c.Status(fiber.StatusUnauthorized).
			JSON(fiber.Map{"error": "malformed jwt"})
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return c.Status(fiber.StatusUnauthorized).
			JSON(fiber.Map{"error": "undecodable jwt"})
	}
	var claims struct {
		Flags []string `json:"flags"`
	}
	if err := json.Unmarshal(payload, &claims); err != nil {
		return c.Status(fiber.StatusUnauthorized).
			JSON(fiber.Map{"error": "undecodable jwt"})
	}
	for _, f := range claims.Flags {
		if f == AdminFlag {
			return c.Next()
		}
	}
	return c.Status(fiber.StatusForbidden).
		JSON(fiber.Map{"error": "missing " + AdminFlag + " flag"})
}
