package auth

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
)

// F17-Δ21 #371: Ed25519 signing/verification helper (OpenBot team-client/ed25519.ts).
func GenerateEd25519Pair() (ed25519.PublicKey, ed25519.PrivateKey, error) {
	return ed25519.GenerateKey(rand.Reader)
}

func SignEd25519Base64(priv ed25519.PrivateKey, payload []byte) string {
	return base64.RawURLEncoding.EncodeToString(ed25519.Sign(priv, payload))
}

func VerifyEd25519Base64(pub ed25519.PublicKey, payload []byte, sigB64 string) bool {
	sig, err := base64.RawURLEncoding.DecodeString(sigB64)
	if err != nil || len(sig) != ed25519.SignatureSize || len(pub) != ed25519.PublicKeySize {
		return false
	}
	return ed25519.Verify(pub, payload, sig)
}
