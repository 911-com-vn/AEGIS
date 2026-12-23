package worker

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	jose "github.com/go-jose/go-jose/v3"
	"github.com/go-jose/go-jose/v3/jwt"
)

// MaxWorkloadTokenTTL is a hard upper bound on short-lived workload JWTs (W14).
const MaxWorkloadTokenTTL = 15 * time.Minute

// WorkloadClaims are the claims carried by a W14 workload JWT. No credential
// value is ever embedded in the token.
type WorkloadClaims struct {
	Sub           string   `json:"sub"`    // run_id
	WS            string   `json:"ws"`     // workspace_id
	Actor         string   `json:"actor"`  // requesting principal
	Worker        string   `json:"worker"` // worker name
	Chain         string   `json:"chain,omitempty"`
	AllowedEgress []string `json:"allowed_egress,omitempty"`
	AllowedMCP    []string `json:"allowed_mcp,omitempty"`
	JTI           string   `json:"jti"`
	ISS           string   `json:"iss"`
	AUD           string   `json:"aud"`
	EXP           int64    `json:"exp"`
	NBF           int64    `json:"nbf"`
}

// GenerateWorkloadKey generates an Ed25519 signing key pair for the gateway.
// In production the private key should come from AEGIS_WORKLOAD_JWT_KEY so the
// external egress broker can verify tokens with the matching public key.
func GenerateWorkloadKey() (ed25519.PrivateKey, ed25519.PublicKey, error) {
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	return priv, priv.Public().(ed25519.PublicKey), nil
}

// NewWorkloadTokenIssuer returns the WorkloadTokenIssuer func used by Service.
// TTL is clamped to MaxWorkloadTokenTTL (design: run timeout + 5m, hard cap).
func NewWorkloadTokenIssuer(priv ed25519.PrivateKey, ttl time.Duration, issuer, audience string) func(runID, workspaceID, principalID, worker string) (string, string, error) {
	if ttl <= 0 || ttl > MaxWorkloadTokenTTL {
		ttl = MaxWorkloadTokenTTL
	}
	if issuer == "" {
		issuer = "aegis-gateway"
	}
	if audience == "" {
		audience = "aegis-egress-broker"
	}
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.EdDSA, Key: priv}, (&jose.SignerOptions{}).WithType("JWT"))
	return func(runID, workspaceID, principalID, worker string) (string, string, error) {
		if err != nil {
			return "", "", err
		}
		if strings.TrimSpace(runID) == "" || strings.TrimSpace(workspaceID) == "" {
			return "", "", fmt.Errorf("%s: run_id and workspace_id are required for workload JWT", ErrBrokerPolicyDenied)
		}
		var jtiBytes [16]byte
		if _, rerr := rand.Read(jtiBytes[:]); rerr != nil {
			return "", "", rerr
		}
		jti := "wjti_" + hex.EncodeToString(jtiBytes[:])
		now := time.Now().UTC()
		claims := WorkloadClaims{
			Sub: runID, WS: workspaceID, Actor: principalID,
			Worker: worker, JTI: jti, ISS: issuer, AUD: audience,
			NBF: now.Unix(), EXP: now.Add(ttl).Unix(),
		}
		raw, serr := jwt.Signed(signer).Claims(claims).CompactSerialize()
		if serr != nil {
			return "", "", serr
		}
		return raw, jti, nil
	}
}

// VerifyWorkloadToken verifies an EdDSA workload JWT for the egress broker.
// It rejects wrong alg, signature, issuer, audience, expiry, nbf and missing
// required claims. State checks (active jti / invocation) belong to the broker.
func VerifyWorkloadToken(raw string, pub ed25519.PublicKey, issuer, audience string, now time.Time) (*WorkloadClaims, error) {
	if len(pub) != ed25519.PublicKeySize {
		return nil, fmt.Errorf("%s: invalid broker public key", ErrBrokerPolicyDenied)
	}
	jws, err := jose.ParseSigned(raw)
	if err != nil {
		return nil, fmt.Errorf("%s: malformed workload token", ErrBrokerPolicyDenied)
	}
	if len(jws.Signatures) != 1 || jws.Signatures[0].Header.Algorithm != string(jose.EdDSA) {
		return nil, fmt.Errorf("%s: workload token must use EdDSA", ErrBrokerPolicyDenied)
	}
	payload, err := jws.Verify(pub)
	if err != nil {
		return nil, fmt.Errorf("%s: invalid workload token signature", ErrBrokerPolicyDenied)
	}
	var c WorkloadClaims
	if err := json.Unmarshal(payload, &c); err != nil {
		return nil, fmt.Errorf("%s: invalid workload token claims", ErrBrokerPolicyDenied)
	}
	if c.Sub == "" || c.WS == "" || c.JTI == "" || c.Worker == "" {
		return nil, fmt.Errorf("%s: missing required workload claims", ErrBrokerPolicyDenied)
	}
	if issuer != "" && c.ISS != issuer {
		return nil, fmt.Errorf("%s: workload token issuer mismatch", ErrBrokerPolicyDenied)
	}
	if audience != "" && c.AUD != audience {
		return nil, fmt.Errorf("%s: workload token audience mismatch", ErrBrokerPolicyDenied)
	}
	if now.Unix() < c.NBF || now.Unix() >= c.EXP {
		return nil, fmt.Errorf("%s: workload token outside validity window", ErrBrokerPolicyDenied)
	}
	if c.EXP-c.NBF > int64(MaxWorkloadTokenTTL/time.Second) {
		return nil, fmt.Errorf("%s: workload token TTL exceeds hard cap", ErrBrokerPolicyDenied)
	}
	return &c, nil
}
