package tls

import (
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"os"
)

// LoadClientCAs reads the CA bundle that signs node certificates. An empty
// path means node certificates are not used, and returns nil.
func LoadClientCAs(path string) (*x509.CertPool, error) {
	if path == "" {
		return nil, nil
	}
	pem, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("client CA: %w", err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(pem) {
		return nil, fmt.Errorf("client CA: no certificate in %s", path)
	}
	return pool, nil
}

// VerifyClients makes cfg check a client certificate when one is presented.
// It stays optional at this level because browsers share the listener; the
// node tunnel is what insists on having one.
func VerifyClients(cfg *tls.Config, cas *x509.CertPool) {
	if cas == nil {
		return
	}
	cfg.ClientCAs = cas
	cfg.ClientAuth = tls.VerifyClientCertIfGiven
}
