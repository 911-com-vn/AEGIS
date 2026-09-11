// In-process IdentityProvider for tests. HMAC-SHA256 over a custom payload.
// Not for production use (the test-only key is embedded in code).
package auth

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// MockProvider is an in-process IdentityProvider. Issue(p) produces a signed
// token; Verify(tok) validates signature + issuer + audience + expiry and
// returns the encoded Principal. Test-only.
type MockProvider struct {
	key      []byte
	issuer   string
	audience string
}

// mockPayload is the JSON envelope signed by MockProvider. It carries the
// Principal plus the issuer/audience claims so Verify can enforce them.
type mockPayload struct {
	Principal Principal `json:"principal"`
	Issuer    string    `json:"iss"`
	Audience  string    `json:"aud"`
}

// NewMockProvider constructs a mock with a fixed signing key.
func NewMockProvider(key []byte, issuer, audience string) *MockProvider {
	return &MockProvider{key: key, issuer: issuer, audience: audience}
}

// IssueWithFlags is like Issue but additionally bakes the principal's
// Flags into the signed payload. New callers should prefer this; the
// zero-flag default of Issue is preserved for backward compat.
func (m *MockProvider) IssueWithFlags(p Principal, flags []string) (string, error) {
	p.Flags = append([]string(nil), flags...)
	return m.Issue(p)
}

// Issue produces a token for the given Principal. Sets ExpiresAt to now+1h
// if zero.
func (m *MockProvider) Issue(p Principal) (string, error) {
	if p.ExpiresAt.IsZero() {
		p.ExpiresAt = time.Now().Add(1 * time.Hour)
	}
	payload, err := json.Marshal(mockPayload{
		Principal: p,
		Issuer:    m.issuer,
		Audience:  m.audience,
	})
	if err != nil {
		return "", fmt.Errorf("marshal: %w", err)
	}
	b64 := base64.RawURLEncoding.EncodeToString(payload)
	mac := hmac.New(sha256.New, m.key)
	mac.Write([]byte(b64))
	sig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return b64 + "." + sig, nil
}

// Verify validates and returns the Principal.
func (m *MockProvider) Verify(ctx context.Context, rawToken string) (Principal, error) {
	if rawToken == "" {
		return Principal{}, ErrTokenMissing
	}
	parts := strings.SplitN(rawToken, ".", 2)
	if len(parts) != 2 {
		return Principal{}, ErrTokenInvalid
	}
	mac := hmac.New(sha256.New, m.key)
	mac.Write([]byte(parts[0]))
	expected := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	if !hmac.Equal([]byte(parts[1]), []byte(expected)) {
		return Principal{}, ErrTokenInvalid
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return Principal{}, fmt.Errorf("%w: bad payload encoding", ErrTokenInvalid)
	}
	var pl mockPayload
	if err := json.Unmarshal(payload, &pl); err != nil {
		return Principal{}, fmt.Errorf("%w: bad payload json", ErrTokenInvalid)
	}
	if pl.Issuer != m.issuer {
		return Principal{}, ErrTokenWrongIssuer
	}
	if pl.Audience != m.audience {
		return Principal{}, ErrTokenWrongAud
	}
	if !pl.Principal.ExpiresAt.IsZero() && pl.Principal.ExpiresAt.Before(time.Now()) {
		return Principal{}, ErrTokenExpired
	}
	FillDeptID(&pl.Principal)
	return pl.Principal, nil
}

// Compile-time check
var _ IdentityProvider = (*MockProvider)(nil)

// Keep errors import referenced (per brief).
var _ = errors.New
