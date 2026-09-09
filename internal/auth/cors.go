package auth

import (
	"github.com/gofiber/fiber/v3"
)

// CORS configures an allowlist-driven CORS middleware. Origins not in
// the list get no CORS headers. Per spec §F3.2 S2.
//
// An EMPTY allowlist means "allow all origins" — dev mode only. This
// lets a locally-opened test console (file:// origin, which sends
// Origin: null) reach the gateway without a browser CORS block.
func CORS(app *fiber.App, allowlist []string) {
	allowAll := len(allowlist) == 0
	set := make(map[string]struct{}, len(allowlist))
	for _, o := range allowlist {
		set[o] = struct{}{}
	}
	app.Use(func(c fiber.Ctx) error {
		origin := c.Get("Origin")
		if origin == "" {
			return c.Next()
		}
		if allowAll {
			c.Set("Access-Control-Allow-Origin", origin)
			c.Set("Vary", "Origin")
			c.Set("Access-Control-Allow-Methods", "GET,POST,DELETE,OPTIONS")
			c.Set("Access-Control-Allow-Headers", "Authorization,Content-Type")
			c.Set("Access-Control-Allow-Credentials", "true")
		} else if _, ok := set[origin]; ok {
			c.Set("Access-Control-Allow-Origin", origin)
			c.Set("Vary", "Origin")
			c.Set("Access-Control-Allow-Methods", "GET,POST,DELETE")
			c.Set("Access-Control-Allow-Headers", "Authorization,Content-Type")
			c.Set("Access-Control-Allow-Credentials", "true")
		}
		// Pre-flight short-circuit
		if c.Method() == "OPTIONS" {
			return c.SendStatus(fiber.StatusNoContent)
		}
		return c.Next()
	})
}
