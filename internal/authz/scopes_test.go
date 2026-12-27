package authz

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/aegis/aegis/internal/auth"
	"github.com/gofiber/fiber/v3"
)

func TestHasScopeAndRequireScope(t *testing.T) {
	if !HasScope(auth.Principal{Flags: []string{ScopeFactoryRead}}, ScopeFactoryRead) {
		t.Fatal("exact scope should match")
	}
	if !HasScope(auth.Principal{Flags: []string{"factory.*"}}, ScopeFactoryWrite) {
		t.Fatal("namespace wildcard should match")
	}
	if !HasScope(auth.Principal{Flags: []string{AdminFlag}}, ScopeWorkItemApprove) {
		t.Fatal("admin flag should satisfy all scopes")
	}
	if HasScope(auth.Principal{Kind: auth.KindAgent, Flags: []string{ScopeFactoryRead}}, ScopeFactoryWrite) {
		t.Fatal("read scope must not satisfy write")
	}

	app := fiber.New()
	app.Post("/factories", func(c fiber.Ctx) error {
		var p auth.Principal
		switch c.Get("X-Case") {
		case "agent-deny":
			p = auth.Principal{ID: "agt_1", Kind: auth.KindAgent, Workspaces: []string{"ws_1"}, Flags: []string{ScopeFactoryRead}}
		case "agent-allow":
			p = auth.Principal{ID: "agt_1", Kind: auth.KindAgent, Workspaces: []string{"ws_1"}, Flags: []string{ScopeFactoryWrite}}
		case "human-ws":
			p = auth.Principal{ID: "usr_1", Kind: auth.KindHuman, Workspaces: []string{"ws_1"}}
		}
		c.Locals("auth.principal", p)
		return c.Next()
	}, RequireScope(ScopeFactoryWrite), func(c fiber.Ctx) error {
		return c.SendStatus(http.StatusOK)
	})

	cases := []struct {
		name string
		want int
	}{
		{"agent-deny", http.StatusForbidden},
		{"agent-allow", http.StatusOK},
		{"human-ws", http.StatusOK},
	}
	for _, tc := range cases {
		req := httptest.NewRequest(http.MethodPost, "/factories", nil)
		req.Header.Set("X-Case", tc.name)
		resp, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != tc.want {
			t.Fatalf("%s: status=%d, want %d", tc.name, resp.StatusCode, tc.want)
		}
	}
}
