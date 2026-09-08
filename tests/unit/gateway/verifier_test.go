package gateway

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/capability"
	"github.com/go-jose/go-jose/v3"
	"github.com/gofiber/fiber/v3"
)

// newTestSigningKey returns a fresh RSA-2048 keypair for capability
// middleware tests. The same pair mints and verifies so the only way
// the verifier rejects is through algorithm/issuer/audience/expiry.
func newTestSigningKey(t *testing.T) (*rsa.PrivateKey, *rsa.PublicKey) {
	t.Helper()
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("rsa.GenerateKey: %v", err)
	}
	return priv, &priv.PublicKey
}

// TestVerifierExtractsClaims verifies that RequireCapability validates a
// bearer token and stores the decoded Claims in the request context for
// downstream handlers to read via capability.ClaimsFrom.
//
// The downstream handler also calls capability.PrincipalFrom to confirm
// the helper derives an auth.Principal of kind "agent" from the Claims.
func TestVerifierExtractsClaims(t *testing.T) {
	priv, pub := newTestSigningKey(t)
	signer, err := jose.NewSigner(
		jose.SigningKey{Algorithm: jose.RS256, Key: priv},
		(&jose.SignerOptions{}).WithType("JWT"),
	)
	if err != nil {
		t.Fatalf("jose.NewSigner: %v", err)
	}
	issuer := capability.NewJWTIssuer(signer, pub, "aegis:test", "ws_test")

	now := time.Now()
	raw, err := issuer.Issue(context.Background(), capability.Claims{
		Subject:   "agt_test",
		Workspace: "ws_test",
		Scope:     capability.Scope{"git.push"},
		RiskClass: capability.RiskWriteShared,
		IssuedAt:  now,
		ExpiresAt: now.Add(time.Hour),
	})
	if err != nil {
		t.Fatalf("Issue: %v", err)
	}

	var (
		seenClaims       capability.Claims
		seenClaimsOK     bool
		seenPrincipal    auth.Principal
		seenPrincipalOK  bool
		handlerReached   bool
	)

	app := fiber.New()
	app.Use(capability.RequireCapability(issuer))
	app.Get("/probe", func(c fiber.Ctx) error {
		handlerReached = true
		seenClaims, seenClaimsOK = capability.ClaimsFrom(c)
		seenPrincipal, seenPrincipalOK = capability.PrincipalFrom(c)
		return c.SendStatus(fiber.StatusOK)
	})

	req := httptest.NewRequest(http.MethodGet, "/probe", nil)
	req.Header.Set("Authorization", "Bearer "+raw)
	resp, err := app.Test(req, fiber.TestConfig{Timeout: 2 * time.Second})
	if err != nil {
		t.Fatalf("app.Test: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("status: got %d want 200, body: %s", resp.StatusCode, body)
	}
	if !handlerReached {
		t.Fatal("downstream handler not reached: middleware blocked valid token")
	}
	if !seenClaimsOK {
		t.Fatal("ClaimsFrom: ok = false, want true")
	}
	if seenClaims.Subject != "agt_test" {
		t.Errorf("Claims.Subject: got %q want %q", seenClaims.Subject, "agt_test")
	}
	if seenClaims.Workspace != "ws_test" {
		t.Errorf("Claims.Workspace: got %q want %q", seenClaims.Workspace, "ws_test")
	}
	if len(seenClaims.Scope) != 1 || seenClaims.Scope[0] != "git.push" {
		t.Errorf("Claims.Scope: got %v want [git.push]", seenClaims.Scope)
	}
	if !seenPrincipalOK {
		t.Fatal("PrincipalFrom: ok = false, want true")
	}
	if seenPrincipal.ID != "agt_test" {
		t.Errorf("Principal.ID: got %q want %q", seenPrincipal.ID, "agt_test")
	}
	if seenPrincipal.Kind != auth.KindAgent {
		t.Errorf("Principal.Kind: got %q want %q", seenPrincipal.Kind, auth.KindAgent)
	}
}

// TestVerifierRejectsExpired verifies that RequireCapability returns 401
// when the bearer token's exp claim is in the past. The downstream
// handler must NOT be reached.
func TestVerifierRejectsExpired(t *testing.T) {
	priv, pub := newTestSigningKey(t)
	signer, err := jose.NewSigner(
		jose.SigningKey{Algorithm: jose.RS256, Key: priv},
		(&jose.SignerOptions{}).WithType("JWT"),
	)
	if err != nil {
		t.Fatalf("jose.NewSigner: %v", err)
	}
	issuer := capability.NewJWTIssuer(signer, pub, "aegis:test", "ws_test")

	past := time.Now().Add(-1 * time.Hour)
	raw, err := issuer.Issue(context.Background(), capability.Claims{
		Subject:   "agt_test",
		Workspace: "ws_test",
		Scope:     capability.Scope{"git.push"},
		RiskClass: capability.RiskWriteShared,
		IssuedAt:  past,
		ExpiresAt: past.Add(15 * time.Minute), // exp is 45m in the past
	})
	if err != nil {
		t.Fatalf("Issue: %v", err)
	}

	handlerReached := false

	app := fiber.New()
	app.Use(capability.RequireCapability(issuer))
	app.Get("/probe", func(c fiber.Ctx) error {
		handlerReached = true
		return c.SendStatus(fiber.StatusOK)
	})

	req := httptest.NewRequest(http.MethodGet, "/probe", nil)
	req.Header.Set("Authorization", "Bearer "+raw)
	resp, err := app.Test(req, fiber.TestConfig{Timeout: 2 * time.Second})
	if err != nil {
		t.Fatalf("app.Test: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusUnauthorized {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("status: got %d want 401, body: %s", resp.StatusCode, body)
	}
	if handlerReached {
		t.Error("downstream handler reached despite expired token")
	}
}
