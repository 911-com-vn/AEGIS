package router

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"

	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/authz"
	"github.com/aegis/aegis/internal/factory/definition"
	"github.com/aegis/aegis/internal/factory/workitem"
)

type fakeQuota struct{ cleared []string }

func (q *fakeQuota) Outages(_ context.Context, ws string) ([]workitem.EngineOutage, error) {
	return []workitem.EngineOutage{{Engine: "claude", Message: ws}}, nil
}

func (q *fakeQuota) Clear(_ context.Context, ws, engine string) (bool, error) {
	q.cleared = append(q.cleared, ws+"/"+engine)
	return engine == "claude", nil
}

type quotaLedger struct {
	audit.Ledger
	got []audit.Event
}

func (l *quotaLedger) Append(_ context.Context, ev audit.Event) (int64, error) {
	l.got = append(l.got, ev)
	return 1, nil
}

func TestEngineQuotaRoutes(t *testing.T) {
	who := auth.Principal{}
	app := fiber.New()
	app.Use(func(c fiber.Ctx) error {
		c.Locals("auth.principal", who)
		return c.Next()
	})
	store, ledger := &fakeQuota{}, &quotaLedger{}
	factories := &opsFakeFactoryStore{factories: map[string]definition.Factory{"fac_1": {ID: "fac_1", WorkspaceID: "ws_a"}}}
	RegisterEngineQuotaRoutes(app.Group("/api/v1"), factories, store, ledger)

	member := auth.Principal{ID: "usr_m", Kind: auth.KindHuman, Workspaces: []string{"ws_a"}}
	stranger := auth.Principal{ID: "usr_s", Kind: auth.KindHuman, Workspaces: []string{"ws_b"}}
	admin := auth.Principal{ID: "usr_a", Kind: auth.KindHuman, Flags: []string{authz.AdminFlag}}
	agent := auth.Principal{ID: "agt", Kind: auth.KindAgent, Flags: []string{authz.AdminFlag}}
	const path = "/api/v1/factories/fac_1/engine-quota"
	for _, tc := range []struct {
		who          auth.Principal
		method, path string
		want         int
	}{
		{member, http.MethodGet, path, 200}, {stranger, http.MethodGet, path, 404},
		{stranger, http.MethodDelete, path + "/claude", 404}, {member, http.MethodDelete, path + "/claude", 403},
		{agent, http.MethodDelete, path + "/claude", 403}, {admin, http.MethodDelete, path + "/codex", 404},
		{admin, http.MethodDelete, path + "/claude", 200},
	} {
		who = tc.who
		resp, err := app.Test(httptest.NewRequest(tc.method, tc.path, nil))
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != tc.want {
			t.Errorf("%s %s by %s: %d %s, want %d", tc.method, tc.path, tc.who.ID, resp.StatusCode, body, tc.want)
		}
		if tc.method == http.MethodGet && tc.want == 200 && !strings.Contains(string(body), `"message":"ws_a"`) {
			t.Errorf("body = %s", body)
		}
	}
	if len(store.cleared) != 2 || store.cleared[1] != "ws_a/claude" {
		t.Errorf("cleared = %v", store.cleared)
	}
	if len(ledger.got) != 1 || ledger.got[0].Action != "factory.engine_quota.cleared" || ledger.got[0].PrincipalID != "usr_a" || ledger.got[0].WorkspaceID != "ws_a" {
		t.Errorf("audit = %+v", ledger.got)
	}
}
