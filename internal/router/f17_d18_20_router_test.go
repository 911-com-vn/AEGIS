package router

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/auth"
	"github.com/gofiber/fiber/v3"
)

func TestETagSupportBundleAndNotificationLevels(t *testing.T) {
	app := fiber.New()
	idp := auth.NewMockProvider([]byte("test-secret-0123456789"), "iss", "aud")
	token, err := idp.Issue(auth.Principal{ID: "admin_1", Kind: auth.KindHuman, Flags: []string{"agent.admin.console"}})
	if err != nil {
		t.Fatal(err)
	}
	RegisterSystemWiringRoutes(NewAPIGroup(app, idp, audit.NoopLedger{}), SystemWiringDeps{})

	// #269 Weak ETag + 304 Not Modified
	req1 := httptest.NewRequest(http.MethodGet, "/api/v1/system/capabilities", nil)
	req1.Header.Set("Authorization", "Bearer "+token)
	resp1, err := app.Test(req1)
	if err != nil || resp1.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got err=%v status=%v", err, resp1)
	}
	etag := resp1.Header.Get("ETag")
	if etag == "" {
		t.Fatal("expected ETag header")
	}
	req2 := httptest.NewRequest(http.MethodGet, "/api/v1/system/capabilities", nil)
	req2.Header.Set("Authorization", "Bearer "+token)
	req2.Header.Set("If-None-Match", etag)
	resp2, err := app.Test(req2)
	if err != nil || resp2.StatusCode != http.StatusNotModified {
		t.Fatalf("expected 304, got err=%v status=%v", err, resp2.StatusCode)
	}

	// #286 Support bundle
	reqB := httptest.NewRequest(http.MethodGet, "/api/v1/system/support-bundle", nil)
	reqB.Header.Set("Authorization", "Bearer "+token)
	respB, err := app.Test(reqB)
	if err != nil || respB.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for bundle, got err=%v", err)
	}
	var bundle SupportBundle
	if err := json.NewDecoder(respB.Body).Decode(&bundle); err != nil || !bundle.Redacted {
		t.Fatalf("expected redacted bundle, got err=%v redacted=%v", err, bundle.Redacted)
	}

	// #300 Notification levels
	store := NewAgentNotificationLevelStore()
	if got := store.Get("a1"); got != "all" {
		t.Fatalf("expected all, got %s", got)
	}
	if got := store.Set("a1", "muted"); got != "muted" {
		t.Fatalf("expected muted, got %s", got)
	}
	if !IsSlowRPC(600*time.Millisecond, 500*time.Millisecond) {
		t.Fatal("expected slow rpc")
	}
	ring := NewRelayHistoryRing(2)
	ring.Add("a")
	ring.Add("b")
	ring.Add("c")
	if len(ring.Snapshot()) != 2 || ring.Snapshot()[0] != "b" {
		t.Fatalf("unexpected ring snapshot: %v", ring.Snapshot())
	}

	// Verify /system/drain-status & /system/auth-journal mounted cleanly
	for _, path := range []string{"/api/v1/system/drain-status", "/api/v1/system/auth-journal", "/api/v1/system/node-metrics"} {
		r := httptest.NewRequest(http.MethodGet, path, nil)
		r.Header.Set("Authorization", "Bearer "+token)
		resp, err := app.Test(r)
		if err != nil || resp.StatusCode != http.StatusOK {
			t.Fatalf("expected 200 for %s, got err=%v status=%v", path, err, resp.StatusCode)
		}
	}
}
