package router

import (
	"net"
	"os"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"

	"github.com/aegis/aegis/internal/auth"
)

// RegisterDevAuthRoutes mounts dev-only local sign-in endpoints so operators
// running the gateway with AEGIS_DEV_AUTH=1 can sign into the Admin Console
// with one click instead of manually minting an HMAC bearer token.
//
// Security invariants (fail-closed):
//  1. Never mounts anything unless AEGIS_DEV_AUTH=1 AND mockIDP is non-nil
//     (meaning real OIDC is not active).
//  2. Restricted to loopback clients (127.0.0.1 / ::1) unless
//     AEGIS_DEV_AUTH_ALLOW_REMOTE=1 is explicitly set.
//  3. Sets Cache-Control: no-store on all responses.
func RegisterDevAuthRoutes(app *fiber.App, mockIDP *auth.MockProvider) {
	if app == nil || mockIDP == nil || os.Getenv("AEGIS_DEV_AUTH") != "1" {
		return
	}

	app.Get("/api/dev-auth/status", func(c fiber.Ctx) error {
		c.Set("Cache-Control", "no-store")
		if !devAuthCallerAllowed(c) {
			return c.Status(fiber.StatusForbidden).JSON(fiber.Map{
				"enabled": false,
				"error":   "dev auth is restricted to loopback clients",
			})
		}
		return c.JSON(fiber.Map{
			"enabled": true,
			"mode":    "dev-mock",
		})
	})

	app.Post("/api/dev-auth/token", func(c fiber.Ctx) error {
		c.Set("Cache-Control", "no-store")
		if !devAuthCallerAllowed(c) {
			return c.Status(fiber.StatusForbidden).JSON(fiber.Map{
				"error": "dev auth is restricted to loopback clients",
			})
		}
		expiresAt := time.Now().UTC().Add(24 * time.Hour)
		principal := auth.Principal{
			ID:          "usr_dev_admin",
			Kind:        auth.KindHuman,
			Email:       "dev@local",
			DisplayName: "Local Dev Admin",
			Workspaces:  []string{"ws_default", "ws_aegis", "default", "*"},
			Groups:      []string{"aegis-admins", "aegis-operators", "admin"},
			Flags: []string{
				"agent.admin.console",
				"agent.approve.write.shared",
				"agent.approve.destructive",
			},
			ExpiresAt: expiresAt,
			DeptID:    "dpt_default",
		}
		tok, err := mockIDP.Issue(principal)
		if err != nil {
			return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{
				"error": "failed to issue dev token",
			})
		}
		return c.JSON(fiber.Map{
			"token":      tok,
			"email":      principal.Email,
			"expires_at": expiresAt.Format(time.RFC3339),
		})
	})
}

func devAuthCallerAllowed(c fiber.Ctx) bool {
	if os.Getenv("AEGIS_DEV_AUTH_ALLOW_REMOTE") == "1" {
		return true
	}
	return isLoopbackIP(c.IP())
}

func isLoopbackIP(raw string) bool {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return false
	}
	if host, _, err := net.SplitHostPort(raw); err == nil {
		raw = host
	}
	raw = strings.Trim(raw, "[]")
	ip := net.ParseIP(raw)
	return ip != nil && ip.IsLoopback()
}
