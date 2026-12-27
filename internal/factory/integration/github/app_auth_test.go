package github

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestAppAuthSignsJWTAndCachesToken(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") {
			t.Errorf("missing JWT bearer header")
		}
		if r.URL.Path != "/app/installations/999/access_tokens" {
			t.Errorf("unexpected path %q", r.URL.Path)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"token":      "ghs_test_token",
			"expires_at": time.Now().UTC().Add(30 * time.Minute),
		})
	}))
	defer srv.Close()

	auth := &AppAuth{
		AppID:          "12345",
		InstallationID: "999",
		PrivateKey:     key,
		BaseURL:        srv.URL,
	}
	t1, err := auth.Token(context.Background())
	if err != nil || t1 != "ghs_test_token" {
		t.Fatalf("first Token: %q err=%v", t1, err)
	}
	t2, err := auth.Token(context.Background())
	if err != nil || t2 != "ghs_test_token" {
		t.Fatalf("second Token: %q err=%v", t2, err)
	}
	if calls.Load() != 1 {
		t.Fatalf("expected cached token (1 HTTP call), got %d", calls.Load())
	}
}
