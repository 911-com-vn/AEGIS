package auth

import (
	"github.com/gofiber/fiber/v3"
)

// CORS configures an allowlist-driven CORS middleware. Origins not in
// the list get no CORS headers. Per spec §F3.2 S2.
func CORS(app *fiber.App, allowlist []string) {
	set := make(map[string]struct{}, len(allowlist))
	for _, o := range allowlist {
		set[o] = struct{}{}
	}
	app.Use(func(c fiber.Ctx) error {
		origin := c.Get("Origin")
		if origin == "" {
			return c.Next()
		}
		if _, ok := set[origin]; ok {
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
