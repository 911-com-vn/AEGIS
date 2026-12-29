package router

import (
	"encoding/json"
	"io"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/cluster"
	"github.com/aegis/aegis/internal/factory/decisions"
	"github.com/aegis/aegis/internal/factory/definition"
)

func TestDecisionRoutesAndTool(t *testing.T) {
	dsn := os.Getenv("AEGIS_TEST_PG")
	if dsn == "" {
		t.Skip("set AEGIS_TEST_PG to run")
	}
	pool, err := pgxpool.New(t.Context(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	uniq := time.Now().Format("150405.000000")
	a, b := "ws_a_"+uniq, "ws_b_"+uniq
	store := &decisions.PostgresStore{Pool: pool}
	other, err := store.Add(t.Context(), decisions.Entry{WorkspaceID: b, Decision: "SECRET", MadeByKind: "human", MadeBy: "usr_b"})
	if err != nil {
		t.Fatal(err)
	}

	who := auth.Principal{}
	app := fiber.New()
	app.Use(func(c fiber.Ctx) error {
		c.Locals("auth.principal", who)
		return c.Next()
	})
	RegisterDecisionRoutes(app.Group("/api/v1"), &opsFakeFactoryStore{factories: map[string]definition.Factory{
		"fac_a": {ID: "fac_a", WorkspaceID: a}, "fac_b": {ID: "fac_b", WorkspaceID: b}}}, store)
	call := func(method, path, body string) (int, string) {
		t.Helper()
		req := httptest.NewRequest(method, "/api/v1/workspaces/"+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		resp, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(raw)
	}
	member := auth.Principal{ID: "usr_a", Kind: auth.KindHuman, Workspaces: []string{a}}
	agent := auth.Principal{ID: "agt_a", Kind: auth.KindAgent, Workspaces: []string{a}}
	otherID, _ := json.Marshal(other)
	for _, tc := range []struct {
		who                auth.Principal
		method, path, body string
		want               int
	}{
		{member, "POST", a + "/decisions", `{"factory_id":"fac_a","decision":"Use blue","reasoning":"calm","made_by":"usr_boss","link":"https://x/1"}`, 201},
		{member, "POST", a + "/decisions", `{"decision":" "}`, 400},
		{member, "POST", a + "/decisions", `{"decision":"x","link":"javascript:alert(1)"}`, 400},
		{member, "POST", a + "/decisions", `{"decision":"` + strings.Repeat("x", 1001) + `"}`, 400},
		{member, "POST", a + "/decisions", `{"decision":"x","factory_id":"fac_b"}`, 404},
		{member, "POST", a + "/decisions", `{"decision":"x","about":` + string(otherID) + `}`, 404},
		{agent, "POST", a + "/decisions", `{"decision":"x"}`, 403},
		{member, "POST", b + "/decisions", `{"decision":"x"}`, 404},
		{member, "GET", b + "/decisions", ``, 404},
		{member, "GET", a + "/decisions?before=x", ``, 400},
		{member, "GET", a + "/decisions?made_by_kind=human&factory_id=fac_a&q=calm", ``, 200},
	} {
		who = tc.who
		status, body := call(tc.method, tc.path, tc.body)
		if status != tc.want || strings.Contains(body, "SECRET") {
			t.Errorf("%s %s %.60s: %d %s", tc.method, tc.path, tc.body, status, body)
		}
		if status == 200 && (!strings.Contains(body, `"made_by":"usr_a"`) || strings.Contains(body, "next_before")) {
			t.Errorf("list %s", body)
		}
	}

	runs := cluster.NewRunStateStore()
	runs.SetRecord(cluster.RunRecord{RunID: "run_ok", TaskID: "tsk_x", WorkspaceID: a})
	taskID := "tsk_" + strings.ReplaceAll(uniq, ".", "") + strings.Repeat("0", 14)
	if _, err := pool.Exec(t.Context(), `INSERT INTO work_items (id, workspace_id, factory_id, definition_snapshot_id, source, title, body, state, budget_task_id, budget_limit_tenths, created_by)
		VALUES ($1, $2, 'fac_a', 'fdef_x', 'benchmark', 'x', 'x', 'running', $3, 1, 'usr_a')`, strings.Replace(taskID, "tsk_", "wi_", 1), a, taskID); err != nil {
		t.Fatal(err)
	}
	runs.SetRecord(cluster.RunRecord{RunID: "run_bench", TaskID: taskID, WorkspaceID: a})
	reg := NewMCPRegistry()
	RegisterDecisionMCPTool(reg, store, runs)
	for _, tc := range []struct {
		run, args, want string
	}{
		{"run_ok", `{"query":"blue"}`, "Use blue"}, {"run_ok", `{"query":"secret"}`, `"items":[]`}, {"run_ok", `{"workspace_id":"` + b + `"}`, errMCPNotFound.Error()},
		{"run_bench", `{}`, "not available in a benchmark"}, {"run_gone", `{}`, errMCPNotFound.Error()},
	} {
		p := agent
		p.RunID = tc.run
		out, err := reg.Dispatch(auth.WithPrincipal(t.Context(), p), "aegis_decision_search", json.RawMessage(tc.args))
		got, _ := json.Marshal(out)
		if err != nil {
			got = []byte(err.Error())
		}
		if !strings.Contains(string(got), tc.want) {
			t.Errorf("%s %s: %s", tc.run, tc.args, got)
		}
	}
}
