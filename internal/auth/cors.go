package auth

import (
	"strings"

	"github.com/gofiber/fiber/v3"
)

// CORSOriginsEnv lists the origins allowed to call the API from a browser,
// comma separated. The console is served by the gateway itself, so it needs
// none; set it only for a UI hosted elsewhere (e.g. a Vite dev server).
const CORSOriginsEnv = "AEGIS_CORS_ALLOWED_ORIGINS"

// ParseCORSOrigins splits the CORSOriginsEnv value. "*" is dropped: the
// responses allow credentials, so origins must be named.
func ParseCORSOrigins(raw string) []string {
	var out []string
	for _, o := range strings.Split(raw, ",") {
		o = strings.TrimRight(strings.TrimSpace(o), "/")
		if o != "" && o != "*" {
			out = append(out, o)
		}
	}
	return out
}

// CORS configures an allowlist-driven CORS middleware. Origins not in
// the list get no CORS headers, and an empty list allows none (§F3.2 S2).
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
			c.Set("Access-Control-Allow-Methods", "GET,POST,PUT,PATCH,DELETE,OPTIONS")
			c.Set("Access-Control-Allow-Headers", "Authorization,Content-Type,Idempotency-Key,Last-Event-ID")
			c.Set("Access-Control-Allow-Credentials", "true")
		}
		// Pre-flight short-circuit
		if c.Method() == "OPTIONS" {
			return c.SendStatus(fiber.StatusNoContent)
		}
		return c.Next()
	})
}
