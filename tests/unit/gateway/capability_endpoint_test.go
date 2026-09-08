package gateway

import (
	"bytes"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/capability"
	"github.com/aegis/aegis/internal/router"
	"github.com/go-jose/go-jose/v3"
	"github.com/gofiber/fiber/v3"
)

// newTestSigner returns a freshly generated RSA-2048 key pair for signing
// capability tokens. The same pair is used to mint and to verify; we
// exercise audience mismatches by binding the issuer to a different
// audience value.
func newTestSigner(t *testing.T) (*rsa.PrivateKey, *rsa.PublicKey) {
	t.Helper()
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	return priv, &priv.PublicKey
}

// TestMintCapabilityEndpoint exercises POST /api/v1/capabilities end-to-end
// in-process: it builds a fresh Fiber app, mounts RegisterCapabilityRoutes,
// POSTs a minimal valid request body, and asserts the 201 response carries
// both a token_id and a raw token. Full coverage (auth requirement, DB
// persistence, signed-token round-trip) lives in the integration test.
func TestMintCapabilityEndpoint(t *testing.T) {
	priv, pub := newTestSigner(t)
	signer, err := jose.NewSigner(
		jose.SigningKey{Algorithm: jose.RS256, Key: priv},
		(&jose.SignerOptions{}).WithType("JWT"),
	)
	if err != nil {
		t.Fatalf("jose.NewSigner: %v", err)
	}
	issuer := capability.NewJWTIssuer(signer, pub, "aegis:test", "aegis:gateway")
	ledger := audit.NoopLedger{}

	app := fiber.New()
	api := app.Group("/api/v1")
	router.RegisterCapabilityRoutes(api, issuer, ledger)

	body, err := json.Marshal(map[string]any{
		"subject":      "agt_test",
		"workspace_id": "ws_test",
		"scope":        []string{"git.push"},
		"risk_class":   "write.shared",
		"ttl_seconds":  1800,
		"max_depth":    3,
	})
	if err != nil {
		t.Fatalf("marshal body: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/capabilities", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")

	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("app.Test: %v", err)
	}
	defer resp.Body.Close()
	respBody, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("status: got %d want 201, body: %s", resp.StatusCode, respBody)
	}
	var got struct {
		TokenID string `json:"token_id"`
		Token   string `json:"token"`
	}
	if err := json.Unmarshal(respBody, &got); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if got.TokenID == "" || got.Token == "" {
		t.Errorf("missing token_id or token: %+v", got)
	}
}
