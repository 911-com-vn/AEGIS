package auth

import "crypto/subtle"

// F17-Δ21 #365: Constant-time secret comparison (OpenBot same-secret.ts).
func SameSecret(a, b string) bool {
	if len(a) != len(b) || len(a) == 0 {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}
