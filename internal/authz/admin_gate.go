// Package authz (admin_gate.go) — F5b Admin Console gate.
//
// P0-C2 fix (F0-F11 review): the prior implementation base64-decoded
// the bearer payload directly and trusted the `flags` claim. Any
// unsigned token of the form `Bearer x.<base64url({"flags":["agent.admin.console"]})>.y`
// passed. The fix: rely on the IdentityProvider-verified principal
// (stored on ctx by auth.RequireBearerHandler) and check the principal's
// flags. This is the only secure path — the JWT signature must be
// verified before any claim is trusted.
//
// The gate MUST be registered AFTER auth.RequireBearerHandler(idp) on
// the same group. Anon/unverified requests get 401 from the auth
// middleware; valid tokens with the missing flag get 403 here.
package authz

import (
	"github.com/aegis/aegis/internal/auth"
	"github.com/gofiber/fiber/v3"
)

// AdminFlag is the flag the principal must carry to access the Admin
// Console (per F5b design D2 + arch §F5b).
const AdminFlag = "agent.admin.console"

// HasAdminFlag reports whether a verified principal carries AdminFlag.
func HasAdminFlag(p auth.Principal) bool {
	for _, f := range p.Flags {
		if f == AdminFlag {
			return true
		}
	}
	return false
}

// RequireAdminFlag is a Fiber handler that requires the verified
// principal on ctx to carry the AdminFlag. Returns 401 if no verified
// principal is present (which means auth.RequireBearerHandler did not
// run or rejected the token — in either case the request is not
// authorized to reach the admin console). Returns 403 if the principal
// is verified but lacks the flag.
func RequireAdminFlag(c fiber.Ctx) error {
	p, ok := auth.PrincipalFrom(c)
	if !ok {
		return c.Status(fiber.StatusUnauthorized).
			JSON(fiber.Map{"error": "missing verified principal (auth middleware must run before this gate)"})
	}
	if HasAdminFlag(p) {
		return c.Next()
	}
	return c.Status(fiber.StatusForbidden).
		JSON(fiber.Map{"error": "missing " + AdminFlag + " flag"})
}
