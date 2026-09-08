package gateway

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/capability"
	"github.com/go-jose/go-jose/v3"
)

// newTestIssuer builds a JWTIssuer backed by a fresh 2048-bit RSA key.
func newTestIssuer(t *testing.T, audience string) *capability.JWTIssuer {
	t.Helper()
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("rsa.GenerateKey: %v", err)
	}
	signer, err := jose.NewSigner(
		jose.SigningKey{Algorithm: jose.RS256, Key: priv},
		(&jose.SignerOptions{}).WithType("JWT"),
	)
	if err != nil {
		t.Fatalf("jose.NewSigner: %v", err)
	}
	return capability.NewJWTIssuer(signer, &priv.PublicKey, "aegis:test", audience)
}

func baseClaims(now time.Time) capability.Claims {
	return capability.Claims{
		Subject:   "agt_test",
		Workspace: "ws_test",
		Scope:     capability.Scope{"git.push"},
		RiskClass: capability.RiskWriteShared,
		IssuedAt:  now,
		ExpiresAt: now.Add(15 * time.Minute),
	}
}

func TestIssueAndVerifyRoundTrip(t *testing.T) {
	iss := newTestIssuer(t, "aegis:gateway")
	in := baseClaims(time.Now())

	raw, err := iss.Issue(context.Background(), in)
	if err != nil {
		t.Fatalf("Issue: %v", err)
	}
	if raw == "" {
		t.Fatal("Issue returned empty token")
	}

	got, err := iss.Verify(context.Background(), raw)
	if err != nil {
		t.Fatalf("Verify: %v", err)
	}
	if got.Subject != in.Subject {
		t.Errorf("Subject: got %q want %q", got.Subject, in.Subject)
	}
	if got.Workspace != in.Workspace {
		t.Errorf("Workspace: got %q want %q", got.Workspace, in.Workspace)
	}
	if got.RiskClass != in.RiskClass {
		t.Errorf("RiskClass: got %q want %q", got.RiskClass, in.RiskClass)
	}
	if len(got.Scope) != len(in.Scope) || (len(got.Scope) > 0 && got.Scope[0] != in.Scope[0]) {
		t.Errorf("Scope: got %v want %v", got.Scope, in.Scope)
	}
	if got.ExpiresAt.IsZero() {
		t.Error("ExpiresAt: got zero, want non-zero")
	}
}

func TestVerifyRejectsExpiredToken(t *testing.T) {
	iss := newTestIssuer(t, "aegis:gateway")
	past := time.Now().Add(-1 * time.Hour)
	in := baseClaims(past)
	in.ExpiresAt = past.Add(15 * time.Minute) // exp is in the past

	raw, err := iss.Issue(context.Background(), in)
	if err != nil {
		t.Fatalf("Issue: %v", err)
	}
	if _, err := iss.Verify(context.Background(), raw); err == nil {
		t.Fatal("Verify: expected error for expired token, got nil")
	}
}

func TestVerifyRejectsWrongAudience(t *testing.T) {
	// Build a key shared between signer + verifier so signature is valid;
	// only the audience expectation differs.
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("rsa.GenerateKey: %v", err)
	}
	signer, err := jose.NewSigner(
		jose.SigningKey{Algorithm: jose.RS256, Key: priv},
		(&jose.SignerOptions{}).WithType("JWT"),
	)
	if err != nil {
		t.Fatalf("jose.NewSigner: %v", err)
	}

	// Sign for audience "aegis:other".
	signer_ := capability.NewJWTIssuer(signer, &priv.PublicKey, "aegis:test", "aegis:other")
	raw, err := signer_.Issue(context.Background(), baseClaims(time.Now()))
	if err != nil {
		t.Fatalf("Issue: %v", err)
	}

	// Verifier expects audience "aegis:gateway".
	verifier := capability.NewJWTIssuer(signer, &priv.PublicKey, "aegis:test", "aegis:gateway")
	if _, err := verifier.Verify(context.Background(), raw); err == nil {
		t.Fatal("Verify: expected error for wrong audience, got nil")
	}
}
