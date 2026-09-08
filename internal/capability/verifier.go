package capability

import (
	"context"

	"github.com/aegis/aegis/internal/auth"
	"github.com/gofiber/fiber/v3"
)

// claimsKey is the Fiber Locals key under which RequireCapability stores
// the decoded Claims. Handlers retrieve them via ClaimsFrom.
const claimsKey = "capability.claims"

// TokenVerifier is the contract RequireCapability needs from a token
// verifier. *JWTIssuer satisfies it. Defined locally so this package
// does not depend on a package-level interface that may not exist yet
// (the F4 TokenVerifier interface was planned but never promoted to a
// public name).
type TokenVerifier interface {
	// Verify validates a raw token and returns its decoded Claims.
	// Returns an error if the token is malformed, signed by an
	// untrusted key, issued by an unexpected issuer, addressed to an
	// unexpected audience, or expired.
	Verify(ctx context.Context, raw string) (Claims, error)
}

// RequireCapability is Fiber middleware that validates the
// "Authorization: Bearer <token>" header against the provided
// TokenVerifier and stores the decoded Claims in c.Locals(claimsKey).
//
// Mount this on a route group that requires a capability (NOT the
// /api/v1/capabilities mint endpoint itself, which uses the user's
// OIDC bearer from F3).
//
// On any verification failure (missing header, bad header shape,
// signature mismatch, wrong issuer/audience, expired token) the
// middleware responds 401 with a JSON body and does NOT call c.Next().
// Downstream handlers may assume the Claims are present and valid.
func RequireCapability(v TokenVerifier) fiber.Handler {
	return func(c fiber.Ctx) error {
		hdr := c.Get("Authorization")
		if len(hdr) < 8 || hdr[:7] != "Bearer " {
			return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{
				"error": "missing capability bearer token",
			})
		}
		raw := hdr[7:]
		claims, err := v.Verify(c, raw)
		if err != nil {
			return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{
				"error": "invalid capability token",
			})
		}
		c.Locals(claimsKey, claims)
		return c.Next()
	}
}

// ClaimsFrom returns the Claims stored by RequireCapability, plus ok.
// Returns (zero, false) if the middleware did not run on this request
// (e.g. a route mounted before the capability middleware).
func ClaimsFrom(c fiber.Ctx) (Claims, bool) {
	v := c.Locals(claimsKey)
	if v == nil {
		return Claims{}, false
	}
	cl, ok := v.(Claims)
	return cl, ok
}

// PrincipalFrom returns an auth.Principal derived from the capability
// Claims' Subject. The capability subject is always an agent id
// ("agt_*"), so Kind is always KindAgent. This is a convenience for
// handlers that treat both bearer types (F3 OIDC + F4 capability) the
// same way. For F3 OIDC bearers use auth.PrincipalFrom instead — that
// helper reads a different store and returns a fully-populated
// Principal (email, groups, workspaces).
func PrincipalFrom(c fiber.Ctx) (auth.Principal, bool) {
	cl, ok := ClaimsFrom(c)
	if !ok {
		return auth.Principal{}, false
	}
	return auth.Principal{ID: cl.Subject, Kind: auth.KindAgent}, true
}
