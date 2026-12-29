package knowledge

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

// DF-09: Short-lived HMAC capability tokens bound to an uncached authz_revision
// (inspired by Dify services/knowledge_fs/capability_broker.py).

var (
	ErrCapabilityInvalid = errors.New("knowledge_capability_invalid")
	ErrCapabilityExpired = errors.New("knowledge_capability_expired")
	ErrCapabilityRevoked = errors.New("knowledge_capability_revoked")
)

type CapabilityToken struct {
	WorkspaceID   string `json:"ws"`
	DocumentID    string `json:"doc"`
	Operation     string `json:"op"` // read | write | delete
	AuthzRevision int64  `json:"rev"`
	PrincipalID   string `json:"sub"`
	ExpiresAt     int64  `json:"exp"`
}

// CapabilityBroker issues and verifies short-lived document capability tokens.
type CapabilityBroker struct {
	Secret []byte
	Now    func() time.Time
}

func (b *CapabilityBroker) now() time.Time {
	if b.Now != nil {
		return b.Now().UTC()
	}
	return time.Now().UTC()
}

func (b *CapabilityBroker) Issue(tok CapabilityToken, ttl time.Duration) (string, error) {
	if len(b.Secret) == 0 || tok.WorkspaceID == "" || tok.Operation == "" {
		return "", ErrCapabilityInvalid
	}
	if ttl <= 0 {
		ttl = 60 * time.Second
	}
	tok.ExpiresAt = b.now().Add(ttl).Unix()
	payload, err := json.Marshal(tok)
	if err != nil {
		return "", err
	}
	enc := base64.RawURLEncoding.EncodeToString(payload)
	mac := hmac.New(sha256.New, b.Secret)
	_, _ = mac.Write([]byte(enc))
	sig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return enc + "." + sig, nil
}

// Verify checks signature, expiry, and compares AuthzRevision against the
// caller-supplied fresh (uncached) database revision (DIFY-SEC-03).
func (b *CapabilityBroker) Verify(token string, currentAuthzRev int64) (CapabilityToken, error) {
	if len(b.Secret) == 0 {
		return CapabilityToken{}, ErrCapabilityInvalid
	}
	parts := strings.Split(token, ".")
	if len(parts) != 2 {
		return CapabilityToken{}, ErrCapabilityInvalid
	}
	mac := hmac.New(sha256.New, b.Secret)
	_, _ = mac.Write([]byte(parts[0]))
	wantSig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	if !hmac.Equal([]byte(wantSig), []byte(parts[1])) {
		return CapabilityToken{}, ErrCapabilityInvalid
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return CapabilityToken{}, ErrCapabilityInvalid
	}
	var tok CapabilityToken
	if err := json.Unmarshal(raw, &tok); err != nil {
		return CapabilityToken{}, ErrCapabilityInvalid
	}
	if b.now().Unix() > tok.ExpiresAt {
		return CapabilityToken{}, ErrCapabilityExpired
	}
	if currentAuthzRev > tok.AuthzRevision {
		return CapabilityToken{}, ErrCapabilityRevoked
	}
	return tok, nil
}
