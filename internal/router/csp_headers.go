package router

import "github.com/gofiber/fiber/v3"

// F17-Δ7 #44: Strict Content-Security-Policy middleware for Admin Console
// and dashboard previews (adapted from OpenBot `content-security-policy.ts`).

const DefaultConsoleCSP = "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob:; connect-src 'self' ws: wss:; frame-ancestors 'none'; base-uri 'self'"

func ConsoleCSPMiddleware() fiber.Handler {
	return func(c fiber.Ctx) error {
		c.Set("Content-Security-Policy", DefaultConsoleCSP)
		c.Set("X-Content-Type-Options", "nosniff")
		c.Set("Referrer-Policy", "same-origin")
		return c.Next()
	}
}
