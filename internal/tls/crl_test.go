package tls

import (
	"crypto/x509"
	"encoding/pem"
	"math/big"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// Runs the script operators use, so that its lists and this reader agree.
func TestRevocationsFromScript(t *testing.T) {
	if _, err := exec.LookPath("openssl"); err != nil {
		t.Skip("openssl not installed")
	}
	dir := t.TempDir()
	sh := func(script string) {
		t.Helper()
		cmd := exec.Command("bash", "-euc", script)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
	}
	script, err := filepath.Abs("../../scripts/revoke-node-cert.sh")
	if err != nil {
		t.Fatal(err)
	}
	script = filepath.ToSlash(script)
	sh(`for ca in ca other; do openssl req -x509 -newkey rsa:2048 -nodes -days 2 -subj "/CN=$ca" -keyout $ca-key.pem -out $ca.pem; done
for n in a b; do openssl req -newkey rsa:2048 -nodes -subj "/CN=node-$n" -keyout $n-key.pem -out $n.csr
openssl x509 -req -in $n.csr -CA ca.pem -CAkey ca-key.pem -CAcreateserial -days 2 -out $n.pem; done
"` + script + `" ca.pem ca-key.pem state
"` + script + `" other.pem other-key.pem otherstate`)
	cert := func(name string) *x509.Certificate {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		block, _ := pem.Decode(data)
		c, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	a, b := cert("a.pem"), cert("b.pem")
	crl, ca := filepath.Join(dir, "state/crl.pem"), filepath.Join(dir, "ca.pem")

	if _, err := LoadRevocations(filepath.Join(dir, "otherstate/crl.pem"), ca); err == nil {
		t.Error("accepted a list signed by another CA")
	}
	if _, err := LoadRevocations(ca, ca); err == nil {
		t.Error("accepted a file without a list")
	}
	r, err := LoadRevocations(crl, ca)
	if err != nil {
		t.Fatal(err)
	}
	if r.Revoked(a) {
		t.Error("an empty list revoked a certificate")
	}
	sh(`"` + script + `" ca.pem ca-key.pem state a.pem`)
	r.checked = time.Now().Add(-crlRecheck)
	if !r.Revoked(a) || r.Revoked(b) {
		t.Errorf("after revoking a: a=%v b=%v", r.Revoked(a), r.Revoked(b))
	}
	sh(`"` + script + `" ca.pem ca-key.pem state b.pem`)
	r.checked = time.Now().Add(-crlRecheck)
	if !r.Revoked(a) || !r.Revoked(b) {
		t.Error("the second revocation lost one of the two")
	}
	if err := os.Remove(crl); err != nil {
		t.Fatal(err)
	}
	r.checked = time.Now().Add(-crlRecheck)
	if !r.Revoked(a) {
		t.Error("a missing file reinstated a revoked certificate")
	}
	if (*Revocations)(nil).Revoked(a) {
		t.Error("no list configured, yet revoked")
	}
}

func BenchmarkRevokedParallel(b *testing.B) {
	r := &Revocations{
		checked: time.Now(),
		revoked: map[string]bool{revocationKey([]byte("CN=aegis-ca"), big.NewInt(42)): true},
		serials: []string{"2A"},
	}
	cert := &x509.Certificate{RawIssuer: []byte("CN=aegis-ca"), SerialNumber: big.NewInt(99)}
	b.ResetTimer()
	b.ReportAllocs()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			if r.Revoked(cert) {
				b.Fatal("unexpected revocation")
			}
		}
	})
}
