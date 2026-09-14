package gateway

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/auth"
	"github.com/go-jose/go-jose/v3"
	"github.com/go-jose/go-jose/v3/jwt"
)

func newMockOIDC(t *testing.T, audience string) (*httptest.Server, *rsa.PrivateKey) {
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	srv := httptest.NewServer(mux)
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		cfg := map[string]any{
			"issuer":                                srv.URL,
			"jwks_uri":                              srv.URL + "/jwks",
			"authorization_endpoint":                srv.URL + "/auth",
			"token_endpoint":                        srv.URL + "/token",
			"id_token_signing_alg_values_supported": []string{"RS256"},
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(cfg)
	})
	mux.HandleFunc("/jwks", func(w http.ResponseWriter, r *http.Request) {
		k := &jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{Key: &priv.PublicKey, KeyID: "test", Algorithm: "RS256", Use: "sig"}}}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(k)
	})
	return srv, priv
}

func mintToken(t *testing.T, priv *rsa.PrivateKey, issuer, audience, sub string, exp time.Time) string {
	key := jose.SigningKey{Algorithm: jose.RS256, Key: priv}
	sig, err := jose.NewSigner(key, (&jose.SignerOptions{}).WithType("JWT"))
	if err != nil {
		t.Fatal(err)
	}
	cl := jwt.Claims{
		Issuer:   issuer,
		Subject:  sub,
		Audience: jwt.Audience{audience},
		Expiry:   jwt.NewNumericDate(exp),
		IssuedAt: jwt.NewNumericDate(time.Now()),
	}
	// Email + preferred_username are non-standard JWT claims; keycloak puts them
	// in the payload, so we use a private-claim wrapper struct.
	privCl := struct {
		Email             string `json:"email"`
		PreferredUsername string `json:"preferred_username"`
	}{
		Email: sub + "@example.com",
	}
	raw, err := jwt.Signed(sig).Claims(cl).Claims(privCl).CompactSerialize()
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestKeycloakVerifyValid(t *testing.T) {
	audience := "aegis-test"
	srv, priv := newMockOIDC(t, audience)
	defer srv.Close()

	p, err := auth.NewKeycloakProvider(context.Background(), srv.URL, audience)
	if err != nil {
		t.Fatalf("NewKeycloakProvider: %v", err)
	}

	tok := mintToken(t, priv, srv.URL, audience, "kc", time.Now().Add(1*time.Hour))
	got, err := p.Verify(context.Background(), tok)
	if err != nil {
		t.Fatalf("Verify: %v", err)
	}
	if got.ID != "usr_kc" {
		t.Errorf("ID: got %s", got.ID)
	}
	if got.Email != "kc@example.com" {
		t.Errorf("Email: got %s", got.Email)
	}
}

// principalFromClaims prefixes usr_ and strips hyphens (arch 3.1): a real
// Keycloak sub is a UUID with hyphens, so the AEGIS principal id is a
// valid identifier. Lock that contract in.
func TestKeycloakVerifyStripsHyphensFromSubject(t *testing.T) {
	audience := "aegis-test"
	srv, priv := newMockOIDC(t, audience)
	defer srv.Close()
	p, _ := auth.NewKeycloakProvider(context.Background(), srv.URL, audience)

	tok := mintToken(t, priv, srv.URL, audience, "0c-9d-ee", time.Now().Add(1*time.Hour))
	got, err := p.Verify(context.Background(), tok)
	if err != nil {
		t.Fatalf("Verify: %v", err)
	}
	if got.ID != "usr_0c9dee" {
		t.Errorf("ID: got %s, want usr_0c9dee (usr_ prefix plus hyphens stripped)", got.ID)
	}
}
func TestKeycloakVerifyExpired(t *testing.T) {
	audience := "aegis-test"
	srv, priv := newMockOIDC(t, audience)
	defer srv.Close()
	p, _ := auth.NewKeycloakProvider(context.Background(), srv.URL, audience)

	tok := mintToken(t, priv, srv.URL, audience, "usr_x", time.Now().Add(-1*time.Hour))
	_, err := p.Verify(context.Background(), tok)
	if err == nil {
		t.Error("expected expired error")
	}
}

func TestKeycloakVerifyWrongAudience(t *testing.T) {
	srv, priv := newMockOIDC(t, "aegis-test")
	defer srv.Close()
	p, _ := auth.NewKeycloakProvider(context.Background(), srv.URL, "different-audience")
	tok := mintToken(t, priv, srv.URL, "aegis-test", "usr_y", time.Now().Add(1*time.Hour))
	_, err := p.Verify(context.Background(), tok)
	if err == nil {
		t.Error("expected wrong-audience error")
	}
}
