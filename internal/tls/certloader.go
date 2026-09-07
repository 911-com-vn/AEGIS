// Package tls provides cert loading + periodic refresh.
package tls

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"
)

// RefreshInterval is the recommended CertLoader refresh cadence for the
// production Gateway. 5 minutes keeps the cert in lockstep with the
// Kubernetes Secret update cycle (and short enough that a leaked key is
// replaced quickly) while staying well clear of file-watcher thrash.
const RefreshInterval = 5 * time.Minute

// CertLoader loads a TLS cert from PEM files and atomically refreshes
// the cached snapshot on a fixed interval. Use Snapshot() to read the
// current cert for `tls.Config.Certificates`.
type CertLoader struct {
	certPath string
	keyPath  string
	interval time.Duration

	snapshot atomic.Pointer[certSnapshot]

	stop     chan struct{}
	done     chan struct{}
	stopOnce sync.Once
}

type certSnapshot struct {
	Certificate [][]byte        // raw DER chain
	Leaf        *x509.Certificate
	Cert        tls.Certificate // PEM bytes + private key
}

// NewCertLoader creates a CertLoader that loads (certPath, keyPath) on
// init and refreshes every `interval`. If `interval` is <= 0, no refresh
// goroutine is started.
func NewCertLoader(certPath, keyPath string, interval time.Duration) (*CertLoader, error) {
	l := &CertLoader{
		certPath: certPath,
		keyPath:  keyPath,
		interval: interval,
		stop:     make(chan struct{}),
		done:     make(chan struct{}),
	}
	if err := l.refresh(); err != nil {
		return nil, fmt.Errorf("initial cert load: %w", err)
	}
	if interval > 0 {
		go l.loop()
	} else {
		close(l.done)
	}
	return l, nil
}

func (l *CertLoader) loop() {
	defer close(l.done)
	t := time.NewTicker(l.interval)
	defer t.Stop()
	for {
		select {
		case <-l.stop:
			return
		case <-t.C:
			_ = l.refresh()
		}
	}
}

// Close stops the refresh loop and waits for it to exit.
func (l *CertLoader) Close() error {
	l.stopOnce.Do(func() {
		close(l.stop)
	})
	<-l.done
	return nil
}

func (l *CertLoader) refresh() error {
	cert, err := tls.LoadX509KeyPair(l.certPath, l.keyPath)
	if err != nil {
		return fmt.Errorf("load keypair: %w", err)
	}
	if len(cert.Certificate) == 0 {
		return errors.New("empty certificate chain")
	}
	leaf, err := x509.ParseCertificate(cert.Certificate[0])
	if err != nil {
		return fmt.Errorf("parse leaf: %w", err)
	}
	l.snapshot.Store(&certSnapshot{Certificate: cert.Certificate, Leaf: leaf, Cert: cert})
	return nil
}

// Loaded reports whether a cert is currently in memory.
func (l *CertLoader) Loaded() bool {
	return l.snapshot.Load() != nil
}

// Snapshot returns the current cert (or nil if not loaded).
func (l *CertLoader) Snapshot() (*certSnapshot, error) {
	s := l.snapshot.Load()
	if s == nil {
		return nil, errors.New("no cert loaded")
	}
	return s, nil
}
