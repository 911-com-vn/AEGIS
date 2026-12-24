package router

import (
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"strings"

	"github.com/gofiber/fiber/v3"
)

// F17-Δ18 #269: Weak ETag conditional read middleware adapted from OpenBot
// `src/main/team-api/conditional-read.ts` (SHA-256 base64url, 16 chars).
func ConditionalReadRevision(body []byte) string {
	sum := sha256.Sum256(body)
	return base64.RawURLEncoding.EncodeToString(sum[:])[:16]
}

func WeakETagMiddleware(paths ...string) fiber.Handler {
	allowed := make(map[string]bool, len(paths))
	for _, p := range paths {
		allowed[p] = true
	}
	return func(c fiber.Ctx) error {
		if c.Method() != http.MethodGet || (len(allowed) > 0 && !allowed[c.Path()]) {
			return c.Next()
		}
		if err := c.Next(); err != nil {
			return err
		}
		if c.Response().StatusCode() != http.StatusOK {
			return nil
		}
		body := c.Response().Body()
		if len(body) == 0 {
			return nil
		}
		etag := `W/"` + ConditionalReadRevision(body) + `"`
		c.Set("ETag", etag)
		if strings.TrimSpace(c.Get("If-None-Match")) == etag {
			c.Response().ResetBody()
			return c.SendStatus(http.StatusNotModified)
		}
		return nil
	}
}
