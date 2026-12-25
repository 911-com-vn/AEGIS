package router

import (
	"github.com/aegis/aegis/internal/auth"
	"github.com/gofiber/fiber/v3"
)

// registerMeRoute mounts GET /api/v1/me returning the verified principal's
// identity and flags so the Admin Console can proactively enforce UI guards
// (A8 self-approval disable, S7 agent-kind indicator).
func registerMeRoute(api fiber.Router) {
	if api == nil {
		return
	}
	api.Get("/me", func(c fiber.Ctx) error {
		p, ok := auth.PrincipalFrom(c)
		if !ok || p.ID == "" {
			return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{"error": "unauthorized"})
		}
		flags := p.Flags
		if flags == nil {
			flags = []string{}
		}
		workspaces := p.Workspaces
		if workspaces == nil {
			workspaces = []string{}
		}
		return c.JSON(fiber.Map{
			"id":         p.ID,
			"kind":       string(p.Kind),
			"flags":      flags,
			"workspaces": workspaces,
		})
	})
}
