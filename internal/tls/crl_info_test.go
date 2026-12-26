package tls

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
)

func TestRevocationsInfoAndReload(t *testing.T) {
	var nilRev *Revocations
	if info := nilRev.Info(); info.Configured || len(info.Serials) != 0 {
		t.Fatalf("expected unconfigured info for nil Revocations, got %+v", info)
	}
	if err := nilRev.Reload(); err == nil {
		t.Fatal("expected error reloading nil Revocations")
	}

	dir := t.TempDir()
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	caTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "test-ca"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	caCert, err := x509.ParseCertificate(caDER)
	if err != nil {
		t.Fatal(err)
	}
	caPath := filepath.Join(dir, "ca.pem")
	if err := os.WriteFile(caPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER}), 0o600); err != nil {
		t.Fatal(err)
	}

	crlPath := filepath.Join(dir, "crl.pem")
	writeCRL := func(num int64, serials ...int64) {
		entries := make([]x509.RevocationListEntry, 0, len(serials))
		for _, s := range serials {
			entries = append(entries, x509.RevocationListEntry{
				SerialNumber:   big.NewInt(s),
				RevocationTime: time.Now(),
			})
		}
		crlDER, err := x509.CreateRevocationList(rand.Reader, &x509.RevocationList{
			Number:                    big.NewInt(num),
			ThisUpdate:                time.Now().Add(-time.Minute),
			NextUpdate:                time.Now().Add(time.Hour),
			RevokedCertificateEntries: entries,
		}, caCert, caKey)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(crlPath, pem.EncodeToMemory(&pem.Block{Type: "X509 CRL", Bytes: crlDER}), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	writeCRL(1, 0x0A)
	rev, err := LoadRevocations(crlPath, caPath)
	if err != nil {
		t.Fatalf("LoadRevocations: %v", err)
	}
	info := rev.Info()
	if !info.Configured || info.Count != 1 || info.Serials[0] != "A" {
		t.Fatalf("unexpected initial info: %+v", info)
	}

	// Update CRL on disk and reload immediately without waiting 30s.
	writeCRL(2, 0x0A, 0x1F)
	if err := rev.Reload(); err != nil {
		t.Fatalf("Reload: %v", err)
	}
	info = rev.Info()
	if info.Count != 2 || info.Serials[0] != "1F" || info.Serials[1] != "A" {
		t.Fatalf("unexpected reloaded info: %+v", info)
	}
}
