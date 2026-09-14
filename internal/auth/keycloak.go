// Keycloak OIDC IdentityProvider. Uses coreos/go-oidc for discovery + JWKS
// + go-jose for token signature verification.
package auth

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
)

type KeycloakProvider struct {
	verifier *oidc.IDTokenVerifier
}

// NewKeycloakProvider dials the issuer's /.well-known/openid-configuration
// and returns a verifier for the given audience.
func NewKeycloakProvider(ctx context.Context, issuer, audience string) (*KeycloakProvider, error) {
	if !strings.HasPrefix(issuer, "http://") && !strings.HasPrefix(issuer, "https://") {
		return nil, fmt.Errorf("issuer must be http(s) URL: %q", issuer)
	}
	provider, err := oidc.NewProvider(ctx, issuer)
	if err != nil {
		return nil, fmt.Errorf("oidc discovery: %w", err)
	}
	cfg := &oidc.Config{ClientID: audience}
	v := provider.Verifier(cfg)
	return &KeycloakProvider{verifier: v}, nil
}

// keycloakClaims holds the OIDC IDToken standard fields plus the Keycloak
// profile claims (email, preferred_username) we extract for Principal.
type keycloakClaims struct {
	Email             string   `json:"email"`
	PreferredUsername string   `json:"preferred_username"`
	Groups            []string `json:"groups"`
	// AEGIS extension claims emitted by the realm's client-scope mappers:
	//   aegis_workspaces -> Principal.Workspaces (RBAC workspace access)
	//   aegis_flags      -> Principal.Flags (e.g. "agent.admin.console")
	// These let an OIDC/Keycloak user actually dispatch runs and use the
	// admin console data plane, instead of being an observer.
	Workspaces []string `json:"aegis_workspaces"`
	Flags      []string `json:"aegis_flags"`
}

func (k *KeycloakProvider) Verify(ctx context.Context, rawToken string) (Principal, error) {
	if rawToken == "" {
		return Principal{}, ErrTokenMissing
	}
	idTok, err := k.verifier.Verify(ctx, rawToken)
	if err != nil {
		// Map common oidc errors to our sentinel.
		s := err.Error()
		switch {
		case strings.Contains(s, "expired"):
			return Principal{}, ErrTokenExpired
		case strings.Contains(s, "audience"):
			return Principal{}, ErrTokenWrongAud
		case strings.Contains(s, "issuer"):
			return Principal{}, ErrTokenWrongIssuer
		default:
			return Principal{}, fmt.Errorf("%w: %s", ErrTokenInvalid, s)
		}
	}
	var c keycloakClaims
	if err := idTok.Claims(&c); err != nil {
		return Principal{}, fmt.Errorf("%w: claims: %s", ErrTokenInvalid, err)
	}
	p := principalFromClaims(idTok.Subject, c, idTok.Expiry)
	FillDeptID(&p)
	if err := p.Validate(); err != nil {
		return Principal{}, fmt.Errorf("principal invalid: %w", err)
	}
	return p, nil
}

// principalFromClaims maps verified OIDC claims to an AEGIS Principal. Pure
// and unit-tested; Verify applies it after go-oidc validates the token.
//
// OIDC subjects are Keycloak UUIDs (with hyphens); AEGIS principal IDs must
// match ^(usr|agt)_[a-z0-9_]+$ (Principal.Validate), so we normalize by
// prefixing usr_ and stripping hyphens - a real OIDC login then yields a valid
// AEGIS principal ID. Workspaces + Flags come from the aegis_workspaces /
// aegis_flags claims the realm's client mappers emit, which is what lets an
// OIDC user actually dispatch runs and use the admin data plane.
func principalFromClaims(subject string, c keycloakClaims, exp time.Time) Principal {
	return Principal{
		ID:          "usr_" + strings.ReplaceAll(subject, "-", ""),
		Kind:        KindHuman, // OIDC IDToken; agent auth in F4+
		Email:       c.Email,
		DisplayName: c.PreferredUsername,
		Groups:      c.Groups,
		Workspaces:  c.Workspaces,
		Flags:       c.Flags,
		ExpiresAt:   exp,
	}
}

var _ IdentityProvider = (*KeycloakProvider)(nil)
var _ = errors.New // keep import
