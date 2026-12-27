package router

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/auth"
	"github.com/gofiber/fiber/v3"
)

func TestPolicyConfigRoutesReadOnlyAndValidatedWrite(t *testing.T) {
	dir := t.TempDir()
	intPath := filepath.Join(dir, "aegis_interceptors.yaml")
	t.Setenv("AEGIS_INTERCEPTOR_CONFIG", intPath)
	t.Setenv("AEGIS_CONFIG_WRITE_ENABLED", "")

	app := fiber.New()
	idp := auth.NewMockProvider([]byte("policy-cfg-secret-32-bytes-test!"), "iss", "aud")
	api := app.Group("/api/v1", auth.RequireBearerHandler(idp))
	RegisterPolicyConfigRoutes(api, nil)

	tok, _ := idp.Issue(auth.Principal{
		ID: "usr_admin", Kind: auth.KindHuman, Workspaces: []string{"ws_1"},
		Flags: []string{"agent.admin.console"}, ExpiresAt: time.Now().Add(time.Hour),
	})

	do := func(method, path string, body any) (int, map[string]any) {
		var buf bytes.Buffer
		if body != nil {
			_ = json.NewEncoder(&buf).Encode(body)
		}
		req := httptest.NewRequest(method, path, &buf)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+tok)
		resp, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		var out map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&out)
		return resp.StatusCode, out
	}

	// Default is read-only -> 403 config_write_disabled.
	if st, out := do(http.MethodPut, "/api/v1/system/interceptors", map[string]any{"content": "version: 1\nhooks: []\n"}); st != http.StatusForbidden || out["error"] != "config_write_disabled" {
		t.Fatalf("read-only PUT: status=%d body=%+v", st, out)
	}

	// Enable writes -> invalid YAML fails 400, valid YAML saves 200.
	t.Setenv("AEGIS_CONFIG_WRITE_ENABLED", "1")
	if st, _ := do(http.MethodPut, "/api/v1/system/interceptors", map[string]any{"content": "version: 0\nhooks: []\n"}); st != http.StatusBadRequest {
		t.Fatalf("invalid policy PUT: status=%d, want 400", st)
	}
	valid := "version: 1\nhooks:\n  - id: h1\n    event: PreToolUse\n    hook: redact\n"
	if st, _ := do(http.MethodPut, "/api/v1/system/interceptors", map[string]any{"content": valid}); st != http.StatusOK {
		t.Fatalf("valid policy PUT: status=%d, want 200", st)
	}
	st, got := do(http.MethodGet, "/api/v1/system/interceptors", nil)
	if st != http.StatusOK || got["exists"] != true || got["content"] != valid {
		t.Fatalf("GET after write: status=%d body=%+v", st, got)
	}
}
