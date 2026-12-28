package tls

import (
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"log"
	"os"
	"sort"
	"strings"
	"sync"
	"time"
)

// CRLInfo summarizes the state of the configured client CRL file.
type CRLInfo struct {
	Configured    bool      `json:"configured"`
	Path          string    `json:"path,omitempty"`
	LastCheckedAt time.Time `json:"last_checked_at,omitempty"`
	Count         int       `json:"count"`
	Serials       []string  `json:"serials"`
}

// crlRecheck is how often the revocation file is read again.
const crlRecheck = 30 * time.Second

// Revocations answers whether a node certificate was revoked. It reads a PEM
// file of one or more CRLs, each signed by a CA in the client CA bundle, and
// picks up changes without a restart.
type Revocations struct {
	path string
	cas  []*x509.Certificate

	// reloadMu serializes disk reads + X.509 CRL signature verification so
	// concurrent mTLS handshakes never block on file I/O while a refresh runs.
	reloadMu sync.Mutex

	mu      sync.RWMutex
	checked time.Time
	revoked map[string]bool // issuer + serial
	serials []string        // sorted uppercase hex serials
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
	if r.revoked, r.serials, err = r.read(); err != nil {
		return nil, err
	}
	r.checked = time.Now()
	return r, nil
}

func revocationKey(issuer []byte, serial fmt.Stringer) string {
	return string(issuer) + "\x00" + serial.String()
}

func (r *Revocations) read() (map[string]bool, []string, error) {
	data, err := os.ReadFile(r.path)
	if err != nil {
		return nil, nil, fmt.Errorf("client CRL: %w", err)
	}
	revoked, serialSet, lists := map[string]bool{}, map[string]struct{}{}, 0
	for block, rest := pem.Decode(data); block != nil; block, rest = pem.Decode(rest) {
		if block.Type != "X509 CRL" {
			continue
		}
		list, err := x509.ParseRevocationList(block.Bytes)
		if err != nil {
			return nil, nil, fmt.Errorf("client CRL: %w", err)
		}
		if !r.signedByCA(list) {
			return nil, nil, fmt.Errorf("client CRL: %s has a list that is not signed by a client CA", r.path)
		}
		lists++
		for _, e := range list.RevokedCertificateEntries {
			revoked[revocationKey(list.RawIssuer, e.SerialNumber)] = true
			if e.SerialNumber != nil {
				serialSet[strings.ToUpper(e.SerialNumber.Text(16))] = struct{}{}
			}
		}
	}
	if lists == 0 {
		return nil, nil, fmt.Errorf("client CRL: no list in %s", r.path)
	}
	serials := make([]string, 0, len(serialSet))
	for s := range serialSet {
		serials = append(serials, s)
	}
	sort.Strings(serials)
	return revoked, serials, nil
}

// Info returns a snapshot of the configured CRL file and its revoked serials.
func (r *Revocations) Info() CRLInfo {
	if r == nil {
		return CRLInfo{Configured: false, Serials: []string{}}
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]string, len(r.serials))
	copy(out, r.serials)
	return CRLInfo{
		Configured:    true,
		Path:          r.path,
		LastCheckedAt: r.checked.UTC(),
		Count:         len(out),
		Serials:       out,
	}
}

// Reload forces an immediate re-read of the CRL file. On error, the previous
// revocation list remains active.
func (r *Revocations) Reload() error {
	if r == nil {
		return fmt.Errorf("client CRL not configured")
	}
	r.reloadMu.Lock()
	defer r.reloadMu.Unlock()
	revoked, serials, err := r.read()
	r.mu.Lock()
	defer r.mu.Unlock()
	r.checked = time.Now()
	if err != nil {
		return err
	}
	r.revoked = revoked
	r.serials = serials
	return nil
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
	key := revocationKey(cert.RawIssuer, cert.SerialNumber)

	r.mu.RLock()
	if time.Since(r.checked) < crlRecheck {
		rev := r.revoked[key]
		r.mu.RUnlock()
		return rev
	}
	r.mu.RUnlock()

	r.reloadMu.Lock()
	r.mu.RLock()
	stale := time.Since(r.checked) >= crlRecheck
	if !stale {
		rev := r.revoked[key]
		r.mu.RUnlock()
		r.reloadMu.Unlock()
		return rev
	}
	r.mu.RUnlock()

	revoked, serials, err := r.read()
	r.mu.Lock()
	r.checked = time.Now()
	if err != nil {
		log.Printf("tls: keeping the previous revocations: %v", err)
	} else {
		r.revoked = revoked
		r.serials = serials
	}
	rev := r.revoked[key]
	r.mu.Unlock()
	r.reloadMu.Unlock()
	return rev
}
