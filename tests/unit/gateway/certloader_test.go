package gateway

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/tls"
)

func writeCert(t *testing.T, dir, name string, notAfter time.Time) (string, string) {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "test"},
		NotBefore:             time.Now().Add(-1 * time.Hour),
		NotAfter:              notAfter,
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	if err != nil {
		t.Fatal(err)
	}
	certPath := filepath.Join(dir, name+".crt")
	keyPath := filepath.Join(dir, name+".key")
	certOut, _ := os.Create(certPath)
	defer certOut.Close()
	_ = pem.Encode(certOut, &pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyOut, _ := os.Create(keyPath)
	defer keyOut.Close()
	keyDER, _ := x509.MarshalECPrivateKey(priv)
	_ = pem.Encode(keyOut, &pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	return certPath, keyPath
}

func TestCertLoaderInitial(t *testing.T) {
	dir := t.TempDir()
	cert, key := writeCert(t, dir, "server", time.Now().Add(1*time.Hour))
	loader, err := tls.NewCertLoader(cert, key, time.Minute)
	if err != nil {
		t.Fatalf("NewCertLoader: %v", err)
	}
	if !loader.Loaded() {
		t.Error("expected Loaded() == true after init")
	}
	snap, err := loader.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(snap.Certificate) == 0 {
		t.Error("expected non-empty cert")
	}
}

func TestCertLoaderReloadsOnFileChange(t *testing.T) {
	dir := t.TempDir()
	cert, key := writeCert(t, dir, "server", time.Now().Add(1*time.Hour))
	loader, _ := tls.NewCertLoader(cert, key, 100*time.Millisecond)
	if !loader.Loaded() {
		t.Fatal("initial load failed")
	}
	// Rewrite the cert file with different content (extended expiry).
	writeCert(t, dir, "server", time.Now().Add(24*time.Hour))
	// Wait for the periodic poll.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		snap, _ := loader.Snapshot()
		if snap != nil && snap.Leaf.NotAfter.After(time.Now().Add(2 * time.Hour)) {
			return // success
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("cert was not reloaded within 3s")
}
