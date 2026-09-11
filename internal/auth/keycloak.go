// Keycloak OIDC IdentityProvider. Uses coreos/go-oidc for discovery + JWKS
// + go-jose for token signature verification.
package auth

import (
	"context"
	"errors"
	"fmt"
	"strings"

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
	p := Principal{
		ID:          idTok.Subject,
		Kind:        KindHuman, // OIDC IDToken; agent auth in F4+
		Email:       c.Email,
		DisplayName: c.PreferredUsername,
		Groups:      c.Groups,
		ExpiresAt:   idTok.Expiry,
	}
	FillDeptID(&p)
	if err := p.Validate(); err != nil {
		return Principal{}, fmt.Errorf("principal invalid: %w", err)
	}
	return p, nil
}

var _ IdentityProvider = (*KeycloakProvider)(nil)
var _ = errors.New // keep import
