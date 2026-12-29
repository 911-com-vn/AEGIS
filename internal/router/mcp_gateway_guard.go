package router

import (
	"fmt"
	"net/http"
	"regexp"
	"strings"

	"github.com/gofiber/fiber/v3"
)

var validHostHeaderRe = regexp.MustCompile(`^(?:\[[0-9A-Fa-f:.]+\]|[A-Za-z0-9._-]+)(?::[0-9]{1,5})?$`)

// ValidateMCPRoutes checks at startup that no conflicting route hides or
// shadows the configured MCP transport endpoints (AG-25).
func ValidateMCPRoutes(app *fiber.App, mcpPaths []string) error {
	if app == nil {
		return nil
	}
	routes := app.GetRoutes(false)
	for _, raw := range mcpPaths {
		p := strings.TrimRight(strings.TrimSpace(raw), "/")
		if p == "" {
			p = "/"
		}
		exactPost := 0
		for _, r := range routes {
			if r.Method != http.MethodPost {
				continue
			}
			rp := strings.TrimRight(r.Path, "/")
			if rp == "" {
				rp = "/"
			}
			if rp == p {
				exactPost++
				continue
			}
			if routeShadowsPath(rp, p) {
				return fmt.Errorf("mcp route conflict: route POST %s shadows MCP endpoint %s", rp, p)
			}
		}
		if exactPost > 1 {
			return fmt.Errorf("mcp route conflict: %d POST routes registered at %s", exactPost, p)
		}
	}
	return nil
}

func routeShadowsPath(routePath, targetPath string) bool {
	if routePath == "/*" || routePath == "/+" {
		return true
	}
	rSegs := strings.Split(strings.Trim(routePath, "/"), "/")
	tSegs := strings.Split(strings.Trim(targetPath, "/"), "/")
	if len(rSegs) != len(tSegs) {
		return false
	}
	for i := range rSegs {
		rs := rSegs[i]
		if strings.HasPrefix(rs, ":") || rs == "*" || rs == "+" {
			continue
		}
		if rs != tSegs[i] {
			return false
		}
	}
	return true
}

// MCPHostGuardMiddleware validates the raw HTTP Host header on MCP endpoints
// (AG-25). Forwarding headers (X-Forwarded-Host) are NEVER trusted for routing
// or host validation. Invalid Host returns 400; disallowed Host returns 403.
func MCPHostGuardMiddleware(allowedHosts []string) fiber.Handler {
	allow := map[string]struct{}{}
	for _, h := range allowedHosts {
		n := strings.ToLower(strings.TrimSpace(h))
		if n != "" {
			allow[n] = struct{}{}
		}
	}
	return func(c fiber.Ctx) error {
		rawHost := strings.TrimSpace(string(c.Request().Header.Peek("Host")))
		if rawHost == "" {
			rawHost = strings.TrimSpace(c.Hostname())
		}
		if rawHost == "" || strings.ContainsAny(rawHost, " \t\r\n,/") || !validHostHeaderRe.MatchString(rawHost) {
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "invalid_host"})
		}
		if len(allow) > 0 {
			hostOnly := stripHostPort(rawHost)
			if _, ok := allow[strings.ToLower(rawHost)]; !ok {
				if _, ok2 := allow[strings.ToLower(hostOnly)]; !ok2 {
					return c.Status(http.StatusForbidden).JSON(fiber.Map{"error": "disallowed_host"})
				}
			}
		}
		return c.Next()
	}
}

func stripHostPort(host string) string {
	if strings.HasPrefix(host, "[") {
		if end := strings.IndexByte(host, ']'); end > 0 {
			return host[:end+1]
		}
		return host
	}
	if i := strings.LastIndexByte(host, ':'); i > 0 {
		return host[:i]
	}
	return host
}
