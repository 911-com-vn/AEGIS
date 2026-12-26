package router

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"math/big"
	"net"
	"net/http"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/cluster"
	tlspkg "github.com/aegis/aegis/internal/tls"
	"github.com/gofiber/fiber/v3"
	"github.com/gorilla/websocket"
)

type testCA struct {
	cert *x509.Certificate
	key  *ecdsa.PrivateKey
}

func newTestCA(t *testing.T) testCA {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "test ca"},
		NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, _ := x509.ParseCertificate(der)
	return testCA{cert, key}
}

func (ca testCA) issue(t *testing.T, cn string, usage x509.ExtKeyUsage) tls.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: cn},
		NotAfter: time.Now().Add(time.Hour), ExtKeyUsage: []x509.ExtKeyUsage{usage}, IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1)}}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, ca.cert, &key.PublicKey, ca.key)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}

func TestTunnelRequiresCertificateOfThatNode(t *testing.T) {
	ca, otherCA := newTestCA(t), newTestCA(t)
	pool := x509.NewCertPool()
	pool.AddCert(ca.cert)
	cfg := &tls.Config{Certificates: []tls.Certificate{ca.issue(t, "gateway", x509.ExtKeyUsageServerAuth)}}
	tlspkg.VerifyClients(cfg, pool)

	reg := cluster.NewRegistry()
	app := fiber.New()
	var revoked atomic.Bool
	RegisterTunnelRoute(app, reg, "node-secret", true, func(c *x509.Certificate) bool {
		return revoked.Load() && c.Subject.CommonName == "node-a"
	})
	ln, err := tls.Listen("tcp", "127.0.0.1:0", cfg)
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = app.Listener(ln, fiber.ListenConfig{DisableStartupMessage: true}) }()
	t.Cleanup(func() { _ = app.Shutdown() })

	// connect registers as nodeID, reporting whether the upgrade succeeded.
	connect := func(nodeID string, certs ...tls.Certificate) (*websocket.Conn, bool) {
		d := websocket.Dialer{TLSClientConfig: &tls.Config{RootCAs: pool, Certificates: certs}, HandshakeTimeout: 5 * time.Second}
		conn, _, err := d.Dial("wss://"+ln.Addr().String()+"/aegis/v1/tunnel", http.Header{"Authorization": {"Bearer node-secret"}})
		if err != nil {
			return nil, false
		}
		t.Cleanup(func() { _ = conn.Close() })
		_ = conn.WriteJSON(map[string]string{"kind": "identity", "node_id": nodeID})
		return conn, true
	}
	online := func(id string) bool {
		for _, n := range reg.Online() {
			if n.NodeID == id {
				return true
			}
		}
		return false
	}

	waitOnline := func(id string) {
		t.Helper()
		for deadline := time.Now().Add(5 * time.Second); !online(id); time.Sleep(10 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("%s never registered", id)
			}
		}
	}

	if _, ok := connect("node-a"); ok {
		t.Error("the shared token alone opened a tunnel")
	}
	if _, ok := connect("node-a", otherCA.issue(t, "node-a", x509.ExtKeyUsageClientAuth)); ok {
		t.Error("a certificate from another CA opened a tunnel")
	}
	nodeA := ca.issue(t, "node-a", x509.ExtKeyUsageClientAuth)
	if conn, ok := connect("node-b", nodeA); ok {
		_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
		if _, _, err := conn.ReadMessage(); err == nil || online("node-b") {
			t.Error("node-a's certificate registered node-b")
		}
	} else {
		t.Error("a valid certificate was refused at the upgrade")
	}
	connA, ok := connect("node-a", nodeA)
	if !ok {
		t.Fatal("node-a refused with its own certificate")
	}
	waitOnline("node-a")

	// Revoking the certificate ends the open tunnel and refuses a new one.
	revoked.Store(true)
	_ = connA.WriteJSON(map[string]string{"kind": "heartbeat"})
	_ = connA.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, _, err := connA.ReadMessage(); err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
		t.Errorf("the tunnel stayed open: %v", err)
	}
	if _, ok := connect("node-a", nodeA); ok {
		t.Error("a revoked certificate opened a tunnel")
	}
	if _, ok := connect("node-c", ca.issue(t, "node-c", x509.ExtKeyUsageClientAuth)); !ok {
		t.Fatal("revoking node-a shut out node-c")
	}
	waitOnline("node-c")
}
