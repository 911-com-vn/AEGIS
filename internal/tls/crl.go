package tls

import (
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"log"
	"os"
	"sync"
	"time"
)

// crlRecheck is how often the revocation file is read again.
const crlRecheck = 30 * time.Second

// Revocations answers whether a node certificate was revoked. It reads a PEM
// file of one or more CRLs, each signed by a CA in the client CA bundle, and
// picks up changes without a restart.
type Revocations struct {
	path string
	cas  []*x509.Certificate

	mu      sync.Mutex
	checked time.Time
	revoked map[string]bool // issuer + serial
}

// LoadRevocations reads the revocation file. An empty path returns nil, which
// revokes nothing.
func LoadRevocations(path, caPath string) (*Revocations, error) {
	if path == "" {
		return nil, nil
	}
	data, err := os.ReadFile(caPath)
	if err != nil {
		return nil, fmt.Errorf("client CRL: CA: %w", err)
	}
	r := &Revocations{path: path}
	for block, rest := pem.Decode(data); block != nil; block, rest = pem.Decode(rest) {
		if block.Type != "CERTIFICATE" {
			continue
		}
		ca, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			return nil, fmt.Errorf("client CRL: CA: %w", err)
		}
		r.cas = append(r.cas, ca)
	}
	if r.revoked, err = r.read(); err != nil {
		return nil, err
	}
	r.checked = time.Now()
	return r, nil
}

func revocationKey(issuer []byte, serial fmt.Stringer) string {
	return string(issuer) + "\x00" + serial.String()
}

func (r *Revocations) read() (map[string]bool, error) {
	data, err := os.ReadFile(r.path)
	if err != nil {
		return nil, fmt.Errorf("client CRL: %w", err)
	}
	revoked, lists := map[string]bool{}, 0
	for block, rest := pem.Decode(data); block != nil; block, rest = pem.Decode(rest) {
		if block.Type != "X509 CRL" {
			continue
		}
		list, err := x509.ParseRevocationList(block.Bytes)
		if err != nil {
			return nil, fmt.Errorf("client CRL: %w", err)
		}
		if !r.signedByCA(list) {
			return nil, fmt.Errorf("client CRL: %s has a list that is not signed by a client CA", r.path)
		}
		lists++
		for _, e := range list.RevokedCertificateEntries {
			revoked[revocationKey(list.RawIssuer, e.SerialNumber)] = true
		}
	}
	if lists == 0 {
		return nil, fmt.Errorf("client CRL: no list in %s", r.path)
	}
	return revoked, nil
}

func (r *Revocations) signedByCA(list *x509.RevocationList) bool {
	for _, ca := range r.cas {
		if list.CheckSignatureFrom(ca) == nil {
			return true
		}
	}
	return false
}

// Revoked reports whether cert was revoked. A file that has become unreadable
// leaves the last good list in force.
func (r *Revocations) Revoked(cert *x509.Certificate) bool {
	if r == nil {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if time.Since(r.checked) >= crlRecheck {
		r.checked = time.Now()
		if revoked, err := r.read(); err != nil {
			log.Printf("tls: keeping the previous revocations: %v", err)
		} else {
			r.revoked = revoked
		}
	}
	return r.revoked[revocationKey(cert.RawIssuer, cert.SerialNumber)]
}
