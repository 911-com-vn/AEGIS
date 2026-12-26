package main

import (
	"bytes"
	"crypto/x509"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/cluster"
	"github.com/gofiber/fiber/v3"
)

func TestNormalizeCertSerial(t *testing.T) {
	dec, hexStr, err := normalizeCertSerial("0x1a:2b")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if dec != "6699" || hexStr != "1A2B" {
		t.Fatalf("got dec=%q hex=%q, want 6699 / 1A2B", dec, hexStr)
	}
	dec, hexStr, err = normalizeCertSerial("42")
	if err != nil || dec != "42" || hexStr != "2A" {
		t.Fatalf("got dec=%q hex=%q err=%v", dec, hexStr, err)
	}
	for _, bad := range []string{"", "0", "-5", "xyz"} {
		if _, _, err := normalizeCertSerial(bad); err == nil {
			t.Fatalf("expected error for %q", bad)
		}
	}
}

func TestNodeCertRevocationRoutesAndIsRevoked(t *testing.T) {
	app := fiber.New()
	idp := auth.NewMockProvider([]byte("certs-secret-32-bytes-long-test!"), "iss", "aud")
	reg := cluster.NewRegistry()
	reg.Upsert(cluster.NodeStatus{
		NodeID:        "node_bad_01",
		Online:        true,
		Active:        true,
		LastHeartbeat: time.Now().UTC(),
	})
	ledger := &nodeTestLedger{}
	mgr := newNodeCertRevocationManager(nil, nil, reg, ledger)
	mgr.registerRoutes(app, idp)

	tokAdmin, _ := idp.Issue(auth.Principal{
		ID: "usr_admin", Kind: auth.KindHuman, Workspaces: []string{"ws_default"},
		Flags: []string{"agent.admin.console"}, ExpiresAt: time.Now().Add(time.Hour),
	})

	do := func(method, path string, body any) (int, map[string]any) {
		var buf bytes.Buffer
		if body != nil {
			_ = json.NewEncoder(&buf).Encode(body)
		}
		req := httptest.NewRequest(method, path, &buf)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+tokAdmin)
		resp, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		var out map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&out)
		return resp.StatusCode, out
	}

	// Reload without CRL configured -> 400
	if st, _ := do(http.MethodPost, "/api/v1/nodes/revocations/reload", nil); st != http.StatusBadRequest {
		t.Fatalf("reload without CRL = %d, want 400", st)
	}

	// Revoke invalid serial -> 400
	if st, _ := do(http.MethodPost, "/api/v1/nodes/revocations", map[string]any{"serial": "not-a-serial"}); st != http.StatusBadRequest {
		t.Fatalf("bad serial = %d, want 400", st)
	}

	// Revoke valid hex serial + kick node offline
	st, created := do(http.MethodPost, "/api/v1/nodes/revocations", map[string]any{
		"serial":  "0xDE:AD:BE:EF",
		"node_id": "node_bad_01",
		"reason":  "compromised host",
	})
	if st != http.StatusCreated {
		t.Fatalf("revoke status = %d body=%+v", st, created)
	}
	if created["serial_hex"] != "DEADBEEF" {
		t.Fatalf("serial_hex = %v, want DEADBEEF", created["serial_hex"])
	}
	if node, ok := reg.Get("node_bad_01"); !ok || node.Online {
		t.Fatalf("expected node_bad_01 to be marked offline after revoke, got %+v ok=%v", node, ok)
	}
	cert := &x509.Certificate{SerialNumber: big.NewInt(0xDEADBEEF)}
	if !mgr.IsRevoked(cert) {
		t.Fatal("expected IsRevoked to return true for DEADBEEF")
	}

	// List returns the entry + CRL metadata
	st, listed := do(http.MethodGet, "/api/v1/nodes/revocations", nil)
	if st != http.StatusOK {
		t.Fatalf("list status = %d", st)
	}
	items := listed["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("expected 1 revocation, got %d", len(items))
	}

	// Delete removes it and unrevokes
	if st, _ := do(http.MethodDelete, "/api/v1/nodes/revocations/DEADBEEF", nil); st != http.StatusOK {
		t.Fatalf("delete status = %d", st)
	}
	if mgr.IsRevoked(cert) {
		t.Fatal("expected IsRevoked to return false after delete")
	}
}
