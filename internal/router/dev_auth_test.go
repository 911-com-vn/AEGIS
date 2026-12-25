package router

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/gofiber/fiber/v3"

	"github.com/aegis/aegis/internal/auth"
)

func TestIsLoopbackIP(t *testing.T) {
	cases := []struct {
		in   string
		want bool
	}{
		{"127.0.0.1", true},
		{"127.0.0.1:54321", true},
		{"::1", true},
		{"[::1]:8443", true},
		{"0.0.0.0", false},
		{"203.0.113.10", false},
		{"10.0.0.5:443", false},
		{"", false},
	}
	for _, tc := range cases {
		if got := isLoopbackIP(tc.in); got != tc.want {
			t.Errorf("isLoopbackIP(%q) = %v, want %v", tc.in, got, tc.want)
		}
	}
}

func TestRegisterDevAuthRoutes_DisabledWithoutEnv(t *testing.T) {
	t.Setenv("AEGIS_DEV_AUTH", "")
	app := fiber.New()
	idp := auth.NewMockProvider([]byte("test-dev-auth-secret-32-bytes!!!"), "", "")
	RegisterDevAuthRoutes(app, idp)

	resp, err := app.Test(httptest.NewRequest(http.MethodGet, "/api/dev-auth/status", nil))
	if err != nil {
		t.Fatalf("status request: %v", err)
	}
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 when AEGIS_DEV_AUTH unset, got %d", resp.StatusCode)
	}

	resp2, err := app.Test(httptest.NewRequest(http.MethodPost, "/api/dev-auth/token", nil))
	if err != nil {
		t.Fatalf("token request: %v", err)
	}
	if resp2.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 on POST token when AEGIS_DEV_AUTH unset, got %d", resp2.StatusCode)
	}
}

func TestRegisterDevAuthRoutes_DisabledWhenNilMockIDP(t *testing.T) {
	t.Setenv("AEGIS_DEV_AUTH", "1")
	app := fiber.New()
	RegisterDevAuthRoutes(app, nil)

	resp, err := app.Test(httptest.NewRequest(http.MethodGet, "/api/dev-auth/status", nil))
	if err != nil {
		t.Fatalf("status request: %v", err)
	}
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 when mockIDP is nil, got %d", resp.StatusCode)
	}
}

func TestRegisterDevAuthRoutes_EnabledLoopbackIssuesValidAdminToken(t *testing.T) {
	t.Setenv("AEGIS_DEV_AUTH", "1")
	t.Setenv("AEGIS_DEV_AUTH_ALLOW_REMOTE", "")
	app := fiber.New()
	idp := auth.NewMockProvider([]byte("test-dev-auth-secret-32-bytes!!!"), "", "")
	RegisterDevAuthRoutes(app, idp)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen loopback: %v", err)
	}
	defer ln.Close()
	go func() {
		_ = app.Listener(ln, fiber.ListenConfig{DisableStartupMessage: true})
	}()
	defer app.Shutdown()

	base := "http://" + ln.Addr().String()
	statusResp, err := http.Get(base + "/api/dev-auth/status")
	if err != nil {
		t.Fatalf("status GET: %v", err)
	}
	defer statusResp.Body.Close()
	if statusResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on loopback status, got %d", statusResp.StatusCode)
	}
	var statusBody struct {
		Enabled bool   `json:"enabled"`
		Mode    string `json:"mode"`
	}
	if err := json.NewDecoder(statusResp.Body).Decode(&statusBody); err != nil {
		t.Fatalf("decode status: %v", err)
	}
	if !statusBody.Enabled || statusBody.Mode != "dev-mock" {
		t.Fatalf("unexpected status body: %+v", statusBody)
	}

	tokResp, err := http.Post(base+"/api/dev-auth/token", "application/json", nil)
	if err != nil {
		t.Fatalf("token POST: %v", err)
	}
	defer tokResp.Body.Close()
	if tokResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on loopback token, got %d", tokResp.StatusCode)
	}
	if cc := tokResp.Header.Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("expected Cache-Control: no-store, got %q", cc)
	}
	var tokBody struct {
		Token     string `json:"token"`
		Email     string `json:"email"`
		ExpiresAt string `json:"expires_at"`
	}
	if err := json.NewDecoder(tokResp.Body).Decode(&tokBody); err != nil {
		t.Fatalf("decode token: %v", err)
	}
	if tokBody.Token == "" || tokBody.Email != "dev@local" || tokBody.ExpiresAt == "" {
		t.Fatalf("unexpected token response: %+v", tokBody)
	}

	principal, err := idp.Verify(context.Background(), tokBody.Token)
	if err != nil {
		t.Fatalf("verify issued token: %v", err)
	}
	if principal.Email != "dev@local" || !slices.Contains(principal.Flags, "agent.admin.console") {
		t.Fatalf("unexpected principal: %+v", principal)
	}
}

func TestRegisterDevAuthRoutes_BlocksNonLoopbackByDefault(t *testing.T) {
	t.Setenv("AEGIS_DEV_AUTH", "1")
	t.Setenv("AEGIS_DEV_AUTH_ALLOW_REMOTE", "")
	app := fiber.New()
	idp := auth.NewMockProvider([]byte("test-dev-auth-secret-32-bytes!!!"), "", "")
	RegisterDevAuthRoutes(app, idp)

	// app.Test uses synthetic non-loopback 0.0.0.0 caller IP.
	tokResp, err := app.Test(httptest.NewRequest(http.MethodPost, "/api/dev-auth/token", nil))
	if err != nil {
		t.Fatalf("token request: %v", err)
	}
	if tokResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for non-loopback caller, got %d", tokResp.StatusCode)
	}
}
