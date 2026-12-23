package capability

import (
	"context"
	"crypto/rsa"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/go-jose/go-jose/v3"
	"github.com/go-jose/go-jose/v3/jwt"
)

// jwtHeader is the JOSE header we accept on the incoming token. Anything
// other than RS256 is rejected before signature verification to defeat
// algorithm-confusion attacks.
const expectedAlg = "RS256"

// customClaims holds the F4-specific JWT claims (RFC 7519 standard
// claims iss/sub/aud/iat/exp/jti are carried in jwt.Claims).
type customClaims struct {
	Workspace      string   `json:"workspace_id"`
	Scope          []string `json:"scope"`
	RiskClass      string   `json:"risk_class"`
	Depth          int      `json:"depth"`
	MaxDepth       int      `json:"max_depth"`
	ParentTokenID  string   `json:"parent_token_id,omitempty"`
	AuthorityChain []string `json:"authority_chain"`
	FactoryID      string   `json:"factory_id,omitempty"`
	WorkItemID     string   `json:"work_item_id,omitempty"`
	StageRunID     string   `json:"stage_run_id,omitempty"`
	RunID          string   `json:"run_id,omitempty"`
}

// JWTIssuer signs and verifies RS256 capability tokens. It carries one
// signing key (used to mint tokens) and one verification key (used to
// validate them). In production these are typically the same key pair
// (the gateway mints and verifies its own tokens); tests inject
// different audiences to exercise the audience check.
type JWTIssuer struct {
	signer   jose.Signer
	verify   *rsa.PublicKey
	issuer   string
	audience string
}

// NewJWTIssuer builds a JWTIssuer. The signer is used to Issue; the
// verifyKey is used to Verify. issuer/audience are the expected values
// for the iss/aud claims on every token this issuer produces or
// accepts.
func NewJWTIssuer(signer jose.Signer, verifyKey *rsa.PublicKey, issuer, audience string) *JWTIssuer {
	return &JWTIssuer{
		signer:   signer,
		verify:   verifyKey,
		issuer:   issuer,
		audience: audience,
	}
}

// Issue signs a capability token from the given claims. The returned
// string is the JWS compact serialization (header.payload.signature).
// The standard claims iss/aud/iat/exp are taken from the configured
// issuer/audience and the input's IssuedAt/ExpiresAt; the F4-specific
// fields are taken from the input.
//
// P2-F4 fix (F0-F11 review): Issue now calls Claims.Validate before
// signing. The prior code skipped this entirely — `sub:"root"` was
// accepted because Validate's ID format check (^(usr|agt)_…) and
// depth range were never invoked. Validate enforces:
//   - Subject matches ^(usr|agt)_[a-z0-9_]+$
//   - Workspace matches ^ws_[a-z0-9_]+$
//   - RiskClass ∈ {read, write.local, write.shared, destructive}
//   - 0 <= Depth <= MaxDepth
//   - IssuedAt < ExpiresAt
//
// Mint handlers (cmd/aegis-cli) MUST also call Attenuate(parent, &derived)
// to enforce D1/D2/D3 (depth+1, scope subset, budget equality, max_depth
// non-increase). Validate alone does not catch privilege escalation
// through minted derivatives.
func (j *JWTIssuer) Issue(_ context.Context, in Claims) (string, error) {
	if in.IssuedAt.IsZero() || in.ExpiresAt.IsZero() {
		return "", errors.New("issued_at and expires_at are required")
	}
	if !in.ExpiresAt.After(in.IssuedAt) {
		return "", errors.New("expires_at must be after issued_at")
	}
	if err := in.Validate(); err != nil {
		return "", fmt.Errorf("issue: invalid claims: %w", err)
	}

	std := jwt.Claims{
		Issuer:   j.issuer,
		Subject:  in.Subject,
		Audience: jwt.Audience{j.audience},
		IssuedAt: jwt.NewNumericDate(in.IssuedAt),
		Expiry:   jwt.NewNumericDate(in.ExpiresAt),
	}
	custom := customClaims{
		Workspace:      in.Workspace,
		Scope:          []string(in.Scope),
		RiskClass:      string(in.RiskClass),
		Depth:          in.Depth,
		MaxDepth:       in.MaxDepth,
		ParentTokenID:  in.ParentTokenID,
		AuthorityChain: in.AuthorityChain,
		FactoryID:      in.FactoryID,
		WorkItemID:     in.WorkItemID,
		StageRunID:     in.StageRunID,
		RunID:          in.RunID,
	}

	raw, err := jwt.Signed(j.signer).Claims(std).Claims(custom).CompactSerialize()
	if err != nil {
		return "", fmt.Errorf("jwt sign: %w", err)
	}
	return raw, nil
}

// Verify validates the token's signature, header algorithm, issuer,
// audience, and expiry, then returns the decoded claims. The token is
// rejected if any of those checks fail.
func (j *JWTIssuer) Verify(_ context.Context, raw string) (Claims, error) {
	// Defensive header check before full cryptographic verification:
	// reject any algorithm that is not the one we expect.
	parts := bytesSplit([]byte(raw), []byte("."))
	if len(parts) != 3 {
		return Claims{}, fmt.Errorf("invalid token: expected 3 segments, got %d", len(parts))
	}
	headerBytes, err := base64URLDecode(string(parts[0]))
	if err != nil {
		return Claims{}, fmt.Errorf("decode header: %w", err)
	}
	var header struct {
		Alg string `json:"alg"`
	}
	if err := json.Unmarshal(headerBytes, &header); err != nil {
		return Claims{}, fmt.Errorf("parse header: %w", err)
	}
	if header.Alg != expectedAlg {
		return Claims{}, fmt.Errorf("unsupported algorithm: %q", header.Alg)
	}

	parsed, err := jwt.ParseSigned(raw)
	if err != nil {
		return Claims{}, fmt.Errorf("parse signed: %w", err)
	}

	var std jwt.Claims
	if err := parsed.Claims(j.verify, &std); err != nil {
		return Claims{}, fmt.Errorf("verify std claims: %w", err)
	}

	if std.Issuer != j.issuer {
		return Claims{}, fmt.Errorf("issuer mismatch: got %q want %q", std.Issuer, j.issuer)
	}
	if !std.Audience.Contains(j.audience) {
		return Claims{}, fmt.Errorf("audience mismatch: got %v, want contains %q", std.Audience, j.audience)
	}
	if std.Expiry == nil {
		return Claims{}, errors.New("missing exp claim")
	}
	exp := std.Expiry.Time()
	if !exp.After(time.Now()) {
		return Claims{}, fmt.Errorf("token expired at %s", exp.UTC().Format(time.RFC3339))
	}
	if std.IssuedAt != nil {
		iat := std.IssuedAt.Time()
		if iat.After(time.Now().Add(1 * time.Minute)) {
			return Claims{}, fmt.Errorf("iat in the future: %s", iat.UTC().Format(time.RFC3339))
		}
	}

	var custom customClaims
	if err := parsed.Claims(j.verify, &custom); err != nil {
		return Claims{}, fmt.Errorf("verify custom claims: %w", err)
	}

	out := Claims{
		Subject:        std.Subject,
		Workspace:      custom.Workspace,
		Scope:          custom.Scope,
		RiskClass:      RiskClass(custom.RiskClass),
		Depth:          custom.Depth,
		MaxDepth:       custom.MaxDepth,
		ParentTokenID:  custom.ParentTokenID,
		AuthorityChain: custom.AuthorityChain,
		FactoryID:      custom.FactoryID,
		WorkItemID:     custom.WorkItemID,
		StageRunID:     custom.StageRunID,
		RunID:          custom.RunID,
		IssuedAt:       std.IssuedAt.Time(),
		ExpiresAt:      exp,
	}
	return out, nil
}
