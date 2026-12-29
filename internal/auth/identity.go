// Package auth provides identity verification + RBAC for the Gateway.
//
// IdentityProvider is the interface every auth implementation satisfies.
// Implementations: Mock (in-process, for unit tests) and Keycloak (real OIDC).
package auth

import (
	"context"
	"fmt"
	"regexp"
	"time"

	"github.com/gofiber/fiber/v3"
)

// Kind identifies whether a principal is a human or an agent.
type Kind string

const (
	KindHuman Kind = "human"
	KindAgent Kind = "agent"
)

// Principal carries the verified claims extracted from a bearer token.
// These fields are the only ones downstream RBAC + audit use.
type Principal struct {
	ID          string   // usr_* or agt_*
	Kind        Kind
	Email       string
	DisplayName string
	Workspaces  []string // workspace IDs the principal has access to
	Groups      []string // OIDC groups (used for coarse RBAC)
	// Flags are coarse-grained capability tokens: e.g., "agent.admin.console",
	// "agent.approve.write.shared". The admin gate reads these; the
	// approval decision endpoint also gates agent bearers on Flags
	// per spec §F5 S7 + §F6 D0.
	Flags       []string
	ExpiresAt   time.Time
	// DeptID is the fair-share department (dpt_*). Empty until Verify/FillDeptID.
	DeptID string
	// RunID is set when the caller is the agent inside that run, proven by a
	// run token. InitiatedBy is then who started the root run of its tree.
	RunID       string
	InitiatedBy string
	// ServiceAccountID is set when the rights of the caller are those of a
	// service account: its token, or an agent in a run it started. Flags are then
	// its scopes, and FactoryID the only factory it may touch, if it has one.
	ServiceAccountID string
	FactoryID        string
}

// HasWorkspaceAccess reports whether the principal can act on `workspaceID`.
func (p Principal) HasWorkspaceAccess(workspaceID string) bool {
	for _, w := range p.Workspaces {
		if w == workspaceID {
			return true
		}
	}
	return false
}

// Validate enforces the spec §3.1 ID conventions.
func (p Principal) Validate() error {
	if matched, _ := regexp.MatchString(`^(usr|agt)_[a-z0-9_]+$`, p.ID); !matched {
		return fmt.Errorf("invalid principal ID: %q", p.ID)
	}
	if p.Kind != KindHuman && p.Kind != KindAgent {
		return fmt.Errorf("invalid principal kind: %q", p.Kind)
	}
	return nil
}

var reDept = regexp.MustCompile(`^dpt_[a-z0-9_]+$`)

// DeptFromGroups returns the first groups[i] matching ^dpt_[a-z0-9_]+$
// (claim order, not sorted). Otherwise "dpt_default".
func DeptFromGroups(groups []string) string {
	for _, g := range groups {
		if reDept.MatchString(g) {
			return g
		}
	}
	return "dpt_default"
}

// FillDeptID sets p.DeptID from Groups when it is empty.
func FillDeptID(p *Principal) {
	if p == nil || p.DeptID != "" {
		return
	}
	p.DeptID = DeptFromGroups(p.Groups)
}

// IdentityProvider verifies a raw bearer token and returns the Principal.
// Implementations: Mock, Keycloak. Future: SAML, OIDC generic.
type IdentityProvider interface {
	// Verify validates `rawToken` (the value after "Bearer ") and returns
	// the Principal. Returns an error if the token is invalid, expired,
	// or the signature/issuer/audience do not match.
	Verify(ctx context.Context, rawToken string) (Principal, error)
}

// Errors returned by IdentityProvider.Verify.
var (
	ErrTokenMissing    = fmt.Errorf("auth: token missing")
	ErrTokenInvalid    = fmt.Errorf("auth: token invalid")
	ErrTokenExpired    = fmt.Errorf("auth: token expired")
	ErrTokenWrongIssuer = fmt.Errorf("auth: token wrong issuer")
	ErrTooManyAttempts = fmt.Errorf("auth: too many failed attempts")
	ErrTokenWrongAud    = fmt.Errorf("auth: token wrong audience")
)

type clientIPKey struct{}

// ClientIP is the address of the caller whose token is being verified, or "".
func ClientIP(ctx context.Context) string {
	ip, _ := ctx.Value(clientIPKey{}).(string)
	return ip
}

// ServiceTokenPrefix starts every token of a service account.
const ServiceTokenPrefix = "asa_"

const principalKey = "auth.principal"

// PrincipalFrom retrieves the verified Principal from a Fiber request context.
// Returns the Principal and true if the auth middleware set it.
func PrincipalFrom(c fiber.Ctx) (Principal, bool) {
	v := c.Locals(principalKey)
	if v == nil {
		return Principal{}, false
	}
	p, ok := v.(Principal)
	return p, ok
}

type principalContextKey struct{}

// WithPrincipal attaches a verified Principal to a context so MCP tool
// handlers can read the authenticated caller (F15/F16, finding F3).
func WithPrincipal(ctx context.Context, p Principal) context.Context {
	return context.WithValue(ctx, principalContextKey{}, p)
}

// PrincipalFromContext retrieves the Principal set by WithPrincipal.
func PrincipalFromContext(ctx context.Context) (Principal, bool) {
	p, ok := ctx.Value(principalContextKey{}).(Principal)
	return p, ok
}
