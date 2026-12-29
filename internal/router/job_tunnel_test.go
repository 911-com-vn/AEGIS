package router

import (
	"errors"
	"net/http"
	"os"
	"testing"
)

func TestJobTunnelCreateAuthenticateStripAndClose(t *testing.T) {
	mgr := NewJobTunnelManager(t.TempDir())
	id, tokPath, err := mgr.Create()
	if err != nil {
		t.Fatalf("create failed: %v", err)
	}
	raw, err := os.ReadFile(tokPath)
	if err != nil || len(raw) != 64 {
		t.Fatalf("expected 256-bit hex token file, got len=%d err=%v", len(raw), err)
	}

	hdr := http.Header{}
	hdr.Set(HeaderJobTunnelToken, "wrong-token")
	if err := mgr.AuthenticateAndStrip(id, hdr); !errors.Is(err, ErrJobTunnelNotFound) {
		t.Fatalf("expected wrong token rejected, got %v", err)
	}
	if hdr.Get(HeaderJobTunnelToken) != "" {
		t.Fatal("token header MUST be stripped even on failure")
	}

	hdr.Set(HeaderJobTunnelToken, string(raw))
	if err := mgr.AuthenticateAndStrip(id, hdr); err != nil {
		t.Fatalf("expected valid token accepted, got %v", err)
	}
	if hdr.Get(HeaderJobTunnelToken) != "" {
		t.Fatal("token header MUST be stripped before forwarding")
	}

	mgr.Close(id)
	if _, err := os.Stat(tokPath); !os.IsNotExist(err) {
		t.Fatal("expected token file removed on Close")
	}
}
