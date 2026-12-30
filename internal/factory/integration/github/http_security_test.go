package github

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/redact"
)

func TestAppAuthRefusesRedirectsAndDoesNotLeakJWT(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	var targetHits atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targetHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer target.Close()

	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/steal", http.StatusTemporaryRedirect)
	}))
	defer redirector.Close()

	auth := &AppAuth{
		AppID:          "12345",
		InstallationID: "999",
		PrivateKey:     key,
		BaseURL:        redirector.URL,
	}
	_, err = auth.Token(context.Background())
	if err == nil {
		t.Fatal("expected error on 307 redirect, got nil")
	}
	if !strings.Contains(err.Error(), "307") {
		t.Fatalf("expected 307 status error, got %v", err)
	}
	if targetHits.Load() != 0 {
		t.Fatalf("redirect target was contacted %d times; App JWT leaked!", targetHits.Load())
	}
}

func TestAppAuthRejectsInvalidInstallationID(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"", "../other", "1/2", "1?admin=1", "1#frag", `1\2`} {
		auth := &AppAuth{
			AppID:          "12345",
			InstallationID: bad,
			PrivateKey:     key,
			BaseURL:        "https://api.github.com",
		}
		if _, err := auth.Token(context.Background()); err == nil {
			t.Errorf("expected error for installation id %q", bad)
		}
	}
}

func TestClientRefusesRedirectsAndDoesNotLeakToken(t *testing.T) {
	var targetHits atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targetHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer target.Close()

	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/steal", http.StatusPermanentRedirect)
	}))
	defer redirector.Close()

	client := &Client{
		BaseURL: redirector.URL,
		Token:   "ghs_secret_install_token",
		Timeout: 5 * time.Second,
	}
	_, err := client.CreateComment(context.Background(), "org/repo", 1, "hello", "wi_1", "chain")
	if err == nil {
		t.Fatal("expected error on 308 redirect, got nil")
	}
	if !strings.Contains(err.Error(), "308") {
		t.Fatalf("expected 308 status error, got %v", err)
	}
	if targetHits.Load() != 0 {
		t.Fatalf("redirect target was contacted %d times; GitHub token leaked!", targetHits.Load())
	}
}

func TestGitHubDefaultClientBlocksSSRFAndUserinfo(t *testing.T) {
	blocked := []string{
		"http://user:pass@api.github.com",
		"http://169.254.169.254",
		"http://100.64.0.1",
		"http://[fd00::1]",
		"http://internal.localhost:8080",
	}
	for _, base := range blocked {
		hc, err := newSafeGitHubHTTPClient(base, 2*time.Second)
		if errors.Is(err, redact.ErrSSRFBlocked) {
			continue
		}
		if err != nil {
			t.Fatalf("base %q: unexpected constructor error %v", base, err)
		}
		req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, base+"/test", nil)
		if err != nil {
			t.Fatalf("base %q: new request: %v", base, err)
		}
		resp, err := hc.Do(req)
		if resp != nil {
			_ = resp.Body.Close()
		}
		if !errors.Is(err, redact.ErrSSRFBlocked) {
			t.Errorf("base %q: expected ErrSSRFBlocked, got %v", base, err)
		}
	}
}
