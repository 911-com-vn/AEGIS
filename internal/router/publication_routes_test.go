package router

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/authz"
	"github.com/aegis/aegis/internal/factory/definition"
	"github.com/aegis/aegis/internal/factory/intake"
	"github.com/aegis/aegis/internal/factory/publish"
	"github.com/aegis/aegis/internal/factory/workitem"
)

type fakeCreator struct{ err error }

func (f *fakeCreator) Create(context.Context, workitem.CreateInput) (workitem.WorkItem, bool, error) {
	return workitem.WorkItem{ID: "wi_new"}, false, f.err
}

func TestProposalRoutes(t *testing.T) {
	who := auth.Principal{}
	app := fiber.New()
	app.Use(func(c fiber.Ctx) error {
		c.Locals("auth.principal", who)
		return c.Next()
	})
	factoryID := "fac_r" + time.Now().Format("150405.000000")
	store, items, ledger := &publish.PostgresStore{}, &fakeCreator{}, &quotaLedger{}
	factories := &opsFakeFactoryStore{factories: map[string]definition.Factory{factoryID: {ID: factoryID, WorkspaceID: "ws_a"}}}
	RegisterPublicationRoutes(app.Group("/api/v1"), factories, store, nil, items, ledger)

	member := auth.Principal{ID: "usr_m", Kind: auth.KindHuman, Workspaces: []string{"ws_a"}}
	stranger := auth.Principal{ID: "usr_s", Kind: auth.KindHuman, Workspaces: []string{"ws_b"}}
	admin := auth.Principal{ID: "usr_a", Kind: auth.KindHuman, Flags: []string{authz.AdminFlag}}
	agent := auth.Principal{ID: "agt", Kind: auth.KindAgent, Flags: []string{authz.AdminFlag}}
	type call struct {
		who                auth.Principal
		method, path, body string
		want               int
		says               string
	}
	run := func(calls []call) {
		t.Helper()
		for _, tc := range calls {
			who = tc.who
			req := httptest.NewRequest(tc.method, "/api/v1/factories/"+factoryID+tc.path, strings.NewReader(tc.body))
			req.Header.Set("Content-Type", "application/json")
			resp, err := app.Test(req, fiber.TestConfig{Timeout: 10 * time.Second})
			if err != nil {
				t.Fatal(err)
			}
			body, _ := io.ReadAll(resp.Body)
			if resp.StatusCode != tc.want || !strings.Contains(string(body), tc.says) {
				t.Errorf("%s %s %s by %s: %d %s, want %d %s", tc.method, tc.path, tc.body, tc.who.ID, resp.StatusCode, body, tc.want, tc.says)
			}
		}
	}
	const yes, no = `{"state":"accepted"}`, `{"state":"refused","reason":"on purpose"}`
	put := http.MethodPut
	run([]call{
		{stranger, http.MethodGet, "/proposals", "", 404, ""},
		{stranger, put, "/proposals/prop_1", yes, 404, ""},
		{member, put, "/proposals/prop_1", yes, 403, "admin_required"},
		{agent, put, "/proposals/prop_1", yes, 403, "admin_required"},
		{admin, put, "/proposals/prop_1", `{"state":"expired"}`, 400, "invalid_body"},
		{admin, put, "/proposals/prop_1", `{"state":"refused","reason":" "}`, 400, "reason_required"},
		{admin, put, "/autonomy", `{"acceptance":{"auto":true,"max_risk":"none"}}`, 400, "invalid_max_risk"},
		{admin, put, "/autonomy", `{"acceptance":{"auto":true,"paths":["/etc"]}}`, 400, "invalid_path_pattern"},
		{admin, put, "/autonomy", `{"acceptance":{"auto":true,"expires_at":"2020-01-01T00:00:00Z"}}`, 400, "already_expired"},
	})

	dsn := os.Getenv("AEGIS_TEST_PG")
	if dsn == "" {
		t.Skip("set AEGIS_TEST_PG to run the rest")
	}
	pool, err := pgxpool.New(t.Context(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	store.Pool = pool
	propose := func(origin string) string {
		p, _, err := intake.PostgresStore{PostgresStore: store}.Propose(t.Context(), intake.Proposal{WorkspaceID: "ws_a", FactoryID: factoryID, Origin: origin,
			Source: "scan-bugs", ScanItemID: "wi_s", Repo: "a/b", Stage: "fix", Title: "Wrong total", Body: "x", Files: []string{"a.go"}, Risk: "medium"}, items)
		if err != nil || p.ID == "" || p.WorkItemID != "" {
			t.Fatalf("err = %v, proposal = %+v", err, p)
		}
		return "/proposals/" + p.ID
	}
	first, second := propose("scan:1"), propose("scan:2")
	run([]call{
		{member, http.MethodGet, "/proposals", "", 200, `"title":"Wrong total"`},
		{admin, put, "/proposals/prop_none", yes, 404, "proposal_not_found"},
	})
	items.err = workitem.ErrUnknownStage
	run([]call{{admin, put, first, yes, 422, "unknown_stage"}})
	items.err = nil
	run([]call{
		{admin, put, first, yes, 200, `"work_item_id":"wi_new"`},
		{admin, put, first, no, 409, "proposal_already_decided"},
		{admin, put, second, no, 200, `"decided_by":"usr_a"`},
		// A limit that is not named gets its default, and settings without a policy leave it as it is.
		{admin, put, "/autonomy", `{"acceptance":{"auto":true,"paths":["docs/**"]}}`, 200, `"max_risk":"low","max_open":5`},
		{admin, put, "/autonomy", `{"assigners":["owner"]}`, 200, `"paths":["docs/**"]`},
	})
	var got []string
	for _, ev := range ledger.got {
		got = append(got, ev.Action+" "+ev.PrincipalID)
	}
	if want := "factory.proposal.accepted usr_a,factory.proposal.refused usr_a,factory.autonomy.updated usr_a,factory.autonomy.updated usr_a"; strings.Join(got, ",") != want {
		t.Errorf("audit = %v", got)
	}
}
