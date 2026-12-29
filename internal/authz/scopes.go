// Package authz (scopes.go) — L17 capability scope enforcement for Factory &
// Work Item endpoints (factory.read, factory.write, work_item.read,
// work_item.write, work_item.approve).
//
// Policy:
//   - Verified humans with AdminFlag pass all scopes.
//   - Verified humans without AdminFlag pass workspace-scoped checks as long as
//     they hold at least one workspace (existing Admin Console UX unchanged).
//   - Agents (KindAgent) MUST explicitly carry the required scope flag (or a
//     matching wildcard such as "factory.*" or "*").
//   - AEGIS_ENFORCE_SCOPES=warn logs denials without blocking (rollout mode).
package authz

import (
	"log"
	"os"
	"strings"

	"github.com/aegis/aegis/internal/auth"
	"github.com/gofiber/fiber/v3"
)

const (
	ScopeFactoryRead     = "factory.read"
	ScopeFactoryWrite    = "factory.write"
	ScopeWorkItemRead    = "work_item.read"
	ScopeWorkItemWrite   = "work_item.write"
	ScopeWorkItemApprove = "work_item.approve"
	ScopeRunRead         = "run.read"
	ScopeRunWrite        = "run.write"
	ScopeDataRead        = "data.read"
	ScopeDataWrite       = "data.write"
)

// ServiceAccountScopes are all the scopes a service account can have. Approving,
// changing factory definitions and everything of an admin is left to people.
var ServiceAccountScopes = []string{ScopeFactoryRead, ScopeWorkItemRead, ScopeWorkItemWrite,
	ScopeRunRead, ScopeRunWrite, ScopeDataRead, ScopeDataWrite}

// HasScope reports whether p carries the required capability scope flag.
// Supports exact match, namespace wildcard ("factory.*"), and "*".
func HasScope(p auth.Principal, required string) bool {
	if HasAdminFlag(p) {
		return true
	}
	req := strings.TrimSpace(required)
	if req == "" {
		return true
	}
	prefix := ""
	if i := strings.IndexByte(req, '.'); i > 0 {
		prefix = req[:i] + ".*"
	}
	for _, f := range p.Flags {
		flag := strings.TrimSpace(f)
		if flag == "*" || flag == req || (prefix != "" && flag == prefix) {
			return true
		}
	}
	return false
}

// RequireScope returns a Fiber middleware enforcing L17 capability scopes.
// Human workspace members continue to pass unless explicitly restricted;
// agent bearers must hold the required scope flag in Principal.Flags.
func RequireScope(required string) fiber.Handler {
	return func(c fiber.Ctx) error {
		p, ok := auth.PrincipalFrom(c)
		if !ok {
			return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{
				"error": "missing verified principal",
			})
		}
		if HasScope(p, required) {
			return c.Next()
		}
		// Preserve human workspace-member flows; enforce strictly on agent tokens.
		if p.Kind == auth.KindHuman && len(p.Workspaces) > 0 {
			return c.Next()
		}
		if strings.EqualFold(strings.TrimSpace(os.Getenv("AEGIS_ENFORCE_SCOPES")), "warn") {
			log.Printf("authz: WARN principal=%s kind=%s missing scope=%s path=%s", p.ID, p.Kind, required, c.Path())
			return c.Next()
		}
		return c.Status(fiber.StatusForbidden).JSON(fiber.Map{
			"error":    "scope_denied",
			"required": required,
		})
	}
}
