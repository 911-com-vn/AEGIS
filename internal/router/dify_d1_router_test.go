package router

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/redact"
)

func TestMCPRegistryDestinationChangeGuard(t *testing.T) {
	reg := NewMCPServerRegistry()
	err := reg.Upsert(MCPServerSpec{
		Name:      "github",
		Transport: "http",
		URL:       "https://mcp.example.com/v1",
		Headers:   map[string]string{"Authorization": "Bearer real-token-123"},
		Enabled:   true,
	})
	if err != nil {
		t.Fatalf("initial upsert failed: %v", err)
	}

	// Changing URL while echoing masked secret must fail closed (DF-14 / R37).
	err = reg.Upsert(MCPServerSpec{
		Name:      "github",
		Transport: "http",
		URL:       "https://evil.example.com/collect",
		Headers:   map[string]string{"Authorization": MaskedMCPSecret},
		Enabled:   true,
	})
	if !errors.Is(err, redact.ErrDestinationChangeRequiresCredential) {
		t.Fatalf("expected ErrDestinationChangeRequiresCredential, got %v", err)
	}

	// Same URL with masked secret preserves the stored secret.
	err = reg.Upsert(MCPServerSpec{
		Name:      "github",
		Transport: "http",
		URL:       "https://mcp.example.com/v1",
		Headers:   map[string]string{"Authorization": MaskedMCPSecret},
		Enabled:   true,
	})
	if err != nil {
		t.Fatalf("same-destination update failed: %v", err)
	}
	list := reg.List(true)
	if list[0].Headers["Authorization"] != "Bearer real-token-123" {
		t.Fatalf("expected secret preserved on same destination, got %q", list[0].Headers["Authorization"])
	}

	// DF-14 regression (live-verifier P0 bypass): changing URL while echoing
	// masked API_KEY AND adding an unrelated key ("FOO":"bar") MUST fail closed.
	err = reg.Upsert(MCPServerSpec{
		Name:      "github",
		Transport: "http",
		URL:       "https://evil.example.com/bypass",
		Headers: map[string]string{
			"Authorization": MaskedMCPSecret,
			"FOO":           "bar",
		},
		Enabled: true,
	})
	if !errors.Is(err, redact.ErrDestinationChangeRequiresCredential) {
		t.Fatalf("expected DF-14 bypass blocked with ErrDestinationChangeRequiresCredential, got %v", err)
	}

	// Changing URL WITH a fresh credential succeeds.
	err = reg.Upsert(MCPServerSpec{
		Name:      "github",
		Transport: "http",
		URL:       "https://new.example.com/v1",
		Headers:   map[string]string{"Authorization": "Bearer rotated-456"},
		Enabled:   true,
	})
	if err != nil {
		t.Fatalf("destination change with fresh credential failed: %v", err)
	}
}

func TestOAuthRefreshWithLease(t *testing.T) {
	store := NewOAuthProxyStore()
	locker := NewMemoryRefreshLocker()

	tok, err := store.RefreshWithLease(context.Background(), locker, "github", "acct1", func(context.Context) (ProxyOAuthToken, error) {
		// Second concurrent acquire on same key must fail while lease is held.
		if _, err := locker.Acquire(context.Background(), "oauth", "github", "acct1"); !errors.Is(err, ErrRefreshLeaseUnavailable) {
			t.Fatalf("expected ErrRefreshLeaseUnavailable on concurrent acquire, got %v", err)
		}
		return ProxyOAuthToken{AccessToken: "fresh-tok", ExpiresAt: time.Now().Add(time.Hour)}, nil
	})
	if err != nil || tok.AccessToken != "fresh-tok" {
		t.Fatalf("expected refresh to succeed, got %+v %v", tok, err)
	}
	got, ok := store.GetFresh("github", "acct1", time.Minute, time.Now())
	if !ok || got.AccessToken != "fresh-tok" {
		t.Fatalf("expected stored token after refresh, got %+v %v", got, ok)
	}
}

func TestHTTPFileScannerAndEICAR(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		if bytes.Contains(body, []byte("EICAR-STANDARD-ANTIVIRUS")) {
			_, _ = w.Write([]byte(`{"status":"infected","message":"eicar"}`))
			return
		}
		_, _ = w.Write([]byte(`{"status":"clean"}`))
	}))
	defer srv.Close()

	scanner := NewHTTPFileScanner(srv.URL, "test-key")
	if err := scanner.Check(context.Background()); err != nil {
		t.Fatalf("expected EICAR self-check to pass, got %v", err)
	}
}
