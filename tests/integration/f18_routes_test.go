// tests/integration/f18_routes_test.go — F18 HTTP surface integration
// (R1/R16/R24): bearer auth, factory workspace scope (404 on no access),
// DTO allowlist on scorers/benchmarks, and no leakage of judge credentials.
package integration

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/router"
	"github.com/gofiber/fiber/v3"
)

func f18RouteCall(t *testing.T, app *fiber.App, method, path, token string) (int, []byte) {
	t.Helper()
	req := httptest.NewRequest(method, path, nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("app.Test %s: %v", path, err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, raw
}

func TestF18RoutesAuthScopeAndDTOAllowlist(t *testing.T) {
	h := f18NewHarness(t)
	idp := auth.NewMockProvider([]byte("f18-integration-key-32-bytes!!!"), "test-issuer", "aegis-test")
	app := fiber.New()
	router.RegisterEvalRoutes(router.NewAPIGroup(app, idp, audit.NoopLedger{}), audit.NoopLedger{}, router.EvalDeps{
		Store: h.Store, Service: h.Service, Factory: h.Defs, Env: f18Env(),
	})
	alice, err := idp.Issue(auth.Principal{ID: "usr_alice", Kind: auth.KindHuman, Workspaces: []string{f18WS}})
	if err != nil {
		t.Fatal(err)
	}
	outsider, err := idp.Issue(auth.Principal{ID: "usr_other", Kind: auth.KindHuman, Workspaces: []string{"ws_other"}})
	if err != nil {
		t.Fatal(err)
	}
	scorersPath := "/api/v1/factories/" + f18FacID + "/scorers?include_stats=true"
	benchPath := "/api/v1/factories/" + f18FacID + "/benchmarks"

	for _, path := range []string{scorersPath, benchPath} {
		if status, _ := f18RouteCall(t, app, http.MethodGet, path, ""); status != http.StatusUnauthorized {
			t.Fatalf("%s without bearer: status=%d want 401", path, status)
		}
		if status, _ := f18RouteCall(t, app, http.MethodGet, path, outsider); status != http.StatusNotFound {
			t.Fatalf("%s cross-workspace: status=%d want 404", path, status)
		}
	}
	status, raw := f18RouteCall(t, app, http.MethodGet, scorersPath, alice)
	if status != http.StatusOK {
		t.Fatalf("GET scorers: status=%d body=%s", status, raw)
	}
	var scResp struct {
		Items []map[string]any `json:"items"`
	}
	if err := json.Unmarshal(raw, &scResp); err != nil {
		t.Fatal(err)
	}
	slugs := map[string]bool{}
	for _, it := range scResp.Items {
		slug, _ := it["slug"].(string)
		slugs[slug] = true
		if _, has := it["api_key"]; has {
			t.Fatalf("scorer DTO leaked api_key: %v", it)
		}
		if _, has := it["judge_key"]; has {
			t.Fatalf("scorer DTO leaked judge_key: %v", it)
		}
	}
	if !slugs["quality"] || !slugs["det"] {
		t.Fatalf("scorers missing expected slugs: %v", slugs)
	}
	if strings.Contains(string(raw), "AEGIS_F18_JUDGE_KEY") {
		t.Fatal("GET scorers leaked judge env var name")
	}
	status, raw = f18RouteCall(t, app, http.MethodGet, benchPath, alice)
	if status != http.StatusOK || !strings.Contains(string(raw), `"regression"`) {
		t.Fatalf("GET benchmarks: status=%d body=%s", status, raw)
	}
}
