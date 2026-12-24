package auth

import "testing"

func TestSameSecretAndEd25519(t *testing.T) {
	if !SameSecret("abc", "abc") || SameSecret("abc", "abd") || SameSecret("", "") {
		t.Fatal("SameSecret failed contract")
	}
	pub, priv, err := GenerateEd25519Pair()
	if err != nil {
		t.Fatal(err)
	}
	sig := SignEd25519Base64(priv, []byte("approve:run_1"))
	if !VerifyEd25519Base64(pub, []byte("approve:run_1"), sig) {
		t.Fatal("expected valid Ed25519 signature")
	}
	if VerifyEd25519Base64(pub, []byte("approve:run_2"), sig) {
		t.Fatal("expected tampered payload rejected")
	}
}
