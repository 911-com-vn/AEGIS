package router

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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
	"github.com/aegis/aegis/internal/memory"
	"github.com/aegis/aegis/internal/pages"
	"github.com/aegis/aegis/internal/playbook"
)

func playbookDeps(t *testing.T) (PlaybookDeps, string) {
	dsn := os.Getenv("AEGIS_TEST_PG")
	if dsn == "" {
		t.Skip("set AEGIS_TEST_PG to run")
	}
	pool, err := pgxpool.New(context.Background(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	ws := "ws_pbr_" + time.Now().Format("150405.000000000")
	return PlaybookDeps{Store: playbook.New(pool), Factories: &opsFakeFactoryStore{factories: map[string]definition.Factory{
		"fac_1": {ID: "fac_1", WorkspaceID: ws}, "fac_2": {ID: "fac_2", WorkspaceID: ws}, "fac_x": {ID: "fac_x", WorkspaceID: ws + "_other"},
	}}}, ws
}

func TestPlaybookRoutes(t *testing.T) {
	d, ws := playbookDeps(t)
	who := auth.Principal{}
	app := fiber.New()
	app.Use(func(c fiber.Ctx) error {
		c.Locals("auth.principal", who)
		return c.Next()
	})
	RegisterPlaybookRoutes(app.Group("/api/v1"), d)
	call := func(p auth.Principal, method, path, body string, want int) map[string]any {
		t.Helper()
		who = p
		req := httptest.NewRequest(method, "/api/v1"+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		resp, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != want {
			t.Fatalf("%s %s %s by %s: %d %s, want %d", method, path, body, p.ID, resp.StatusCode, raw, want)
		}
		var out map[string]any
		_ = json.Unmarshal(raw, &out)
		return out
	}
	member := auth.Principal{ID: "usr_m", Kind: auth.KindHuman, Workspaces: []string{ws}}
	stranger := auth.Principal{ID: "usr_s", Kind: auth.KindHuman, Workspaces: []string{ws + "_other"}}
	admin := auth.Principal{ID: "usr_a", Kind: auth.KindHuman, Flags: []string{authz.AdminFlag}}
	agent := auth.Principal{ID: "agt", Kind: auth.KindAgent, Workspaces: []string{ws}, Flags: []string{authz.AdminFlag}}
	const fac = "/factories/fac_1/playbooks"

	call(admin, "PUT", fac+"/page", `{"path":"a.md","content":"one\ntwo"}`, 200)
	call(admin, "PUT", fac+"/page", `{"path":"a.md","content":"one\n2","base_revision":1,"comment":"digit"}`, 200)
	if c := call(admin, "PUT", fac+"/page", `{"path":"a.md","content":"mine","base_revision":1}`, 409); c["current_revision"] != 2.0 {
		t.Errorf("conflict %v", c)
	}
	call(admin, "PUT", fac+"/page", `{"path":"../a.md","content":"x"}`, 400)
	call(member, "GET", fac+"/page?path=..%2Fa.md", "", 400)
	call(member, "PUT", fac+"/page", `{"path":"b.md","content":"x"}`, 403)
	call(agent, "PUT", fac+"/page", `{"path":"b.md","content":"x"}`, 403)
	for _, path := range []string{"", "/page?path=a.md", "/history?path=a.md", "/diff?path=a.md&from=1&to=2", "/proposals"} {
		call(member, "GET", fac+path, "", 200)
		call(stranger, "GET", fac+path, "", 404)
		call(stranger, "GET", "/workspaces/"+ws+"/playbooks"+path, "", 404)
	}
	call(member, "GET", "/factories/fac_2/playbooks/page?path=a.md", "", 404)
	call(member, "GET", "/workspaces/"+ws+"/playbooks/page?path=a.md", "", 404)
	call(member, "GET", fac+"/page?path=a.md&revision=99999999999", "", 404)
	if lines := call(member, "GET", fac+"/diff?path=a.md&from=1&to=2", "", 200)["lines"]; fmt.Sprint(lines) != "[map[op:  text:one] map[op:- text:two] map[op:+ text:2]]" {
		t.Errorf("diff %v", lines)
	}
	call(admin, "DELETE", fac+"/page", `{"path":"a.md","base_revision":2}`, 200)
	call(admin, "POST", fac+"/restore", `{"path":"a.md","base_revision":3,"revision":1}`, 200)

	sp := playbook.Space(ws, "fac_1")
	p, err := d.Store.Propose(t.Context(), sp, playbook.Proposal{Path: "a.md", Base: 4, Content: "better", Why: "w", ProposedBy: "agt"})
	if err != nil {
		t.Fatal(err)
	}
	call(agent, "POST", fac+"/proposals/"+p.ID+"/approve", "", 403)
	call(member, "POST", fac+"/proposals/"+p.ID+"/approve", "", 403)
	call(admin, "POST", "/factories/fac_2/playbooks/proposals/"+p.ID+"/approve", "", 404)
	call(admin, "PUT", fac+"/page", `{"path":"a.md","content":"moved on","base_revision":4}`, 200)
	if c := call(admin, "POST", fac+"/proposals/"+p.ID+"/approve", "", 409); c["error"] != "revision_conflict" || c["current_revision"] != 5.0 {
		t.Errorf("conflict %v", c)
	}
	got := call(admin, "POST", fac+"/proposals/"+p.ID+"/approve", `{"base_revision":5,"content":"both"}`, 200)["page"].(map[string]any)
	if got["author"] != "usr_a" || got["proposed_by"] != "agt" || got["revision"] != 6.0 {
		t.Errorf("approved %v", got)
	}
	call(admin, "POST", fac+"/proposals/"+p.ID+"/refuse", `{"note":"n"}`, 409)
}

func TestPlaybookTools(t *testing.T) {
	d, ws := playbookDeps(t)
	d.RunOrigin = func(_ context.Context, runID string) (string, bool, error) {
		switch runID {
		case "run_fac1":
			return "fac_1", false, nil
		case "run_bench":
			return "fac_1", true, nil
		case "run_chat":
			return "", false, nil
		}
		return "", false, errors.New("unknown")
	}
	ctx := t.Context()
	long := strings.Repeat("<ằ>\n", 6000)
	for _, w := range []struct {
		sp            pages.Space
		path, content string
	}{
		{playbook.Space(ws, "fac_1"), "a.md", "OF-FAC1"}, {playbook.Space(ws, "fac_2"), "b.md", "OF-FAC2"},
		{playbook.Space(ws, ""), "a.md", "OF-WS"}, {playbook.Space(ws, ""), "long.md", long},
		{playbook.Space(ws+"_other", "fac_x"), "x.md", "OF-OTHER"},
	} {
		if _, err := d.Store.Write(ctx, w.sp, pages.Change{Path: w.path, Content: w.content, Author: "usr_a"}); err != nil {
			t.Fatal(err)
		}
	}
	reg := NewMCPRegistry()
	RegisterPlaybookMCPTools(reg, d)
	call := func(runID, tool, args string) (map[string]any, error) {
		p := auth.Principal{ID: "agt_1", Kind: auth.KindAgent, Workspaces: []string{ws}, RunID: runID}
		out, err := reg.Dispatch(auth.WithPrincipal(ctx, p), tool, json.RawMessage(args))
		if err != nil {
			return nil, err
		}
		b, _ := json.MarshalIndent(out, "", "  ")
		if len(b) > ToolOutputMaxChars-500 {
			t.Errorf("%s %s: %d bytes", tool, args, len(b))
		}
		var m map[string]any
		return m, json.Unmarshal(b, &m)
	}
	const read, propose = "aegis_playbook_read", "aegis_playbook_propose"
	for args, want := range map[string]string{`{"path":"a.md"}`: "OF-FAC1", `{"path":"a.md","scope":"workspace"}`: "OF-WS"} {
		if got, err := call("run_fac1", read, args); err != nil || got["content"] != want {
			t.Errorf("%s: %v %v", args, got, err)
		}
	}
	for _, tc := range [][3]string{
		{"run_fac1", read, `{"path":"b.md","factory_id":"fac_2"}`}, // another factory by argument
		{"run_fac1", read, `{"path":"b.md"}`},
		{"run_fac1", read, `{"path":"x.md","factory_id":"fac_x"}`},
		{"run_chat", read, `{"path":"x.md","factory_id":"fac_x"}`},
		{"run_chat", read, `{"path":"a.md","scope":"factory"}`},
		{"run_chat", read, `{"path":"../a.md"}`},
		{"run_bench", read, `{}`},
		{"run_bench", propose, `{"path":"n.md","base_revision":0,"content":"x","why":"y"}`},
		{"run_unknown", read, `{}`},
		{"run_fac1", propose, `{"path":"a.md","base_revision":0,"content":"x","why":"y"}`},
	} {
		if got, err := call(tc[0], tc[1], tc[2]); err == nil {
			t.Errorf("%v: %v", tc, got)
		}
	}
	if list, err := call("run_fac1", read, `{}`); err != nil || len(list["pages"].([]any)) != 3 {
		t.Errorf("list %v %v", list, err)
	}
	var whole strings.Builder
	for next := 0.0; ; {
		got, err := call("run_fac1", read, fmt.Sprintf(`{"path":"long.md","offset":%d}`, int(next)))
		if err != nil {
			t.Fatal(err)
		}
		whole.WriteString(got["content"].(string))
		more, ok := got["next_offset"].(float64)
		if !ok {
			break
		}
		next = more
	}
	if whole.String() != long {
		t.Errorf("the parts make %d bytes of %d", whole.Len(), len(long))
	}

	got, err := call("run_fac1", propose, `{"path":"a.md","base_revision":1,"content":"NEW","why":"y"}`)
	if err != nil || got["scope"] != "factory" || got["state"] != "pending" {
		t.Fatalf("proposal %v %v", got, err)
	}
	if now, _ := call("run_fac1", read, `{"path":"a.md"}`); now["content"] != "OF-FAC1" {
		t.Errorf("a proposal changed the page: %v", now)
	}
	inbox, err := NewPGSearchInboxProvider(d.Store.DB.(*pgxpool.Pool)).Inbox(ctx, 100)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, it := range inbox {
		found = found || (it.Kind == "playbook_proposal" && it.WorkspaceID == ws && it.Href == "/admin/factories/fac_1?tab=playbooks")
	}
	if !found {
		t.Error("the proposal is not in the inbox")
	}
}

// New playbooks are pages, so the memory pool takes no more of them.
func TestMemoryTakesNoNewPlaybook(t *testing.T) {
	app := fiber.New()
	app.Use(func(c fiber.Ctx) error {
		c.Locals("auth.principal", auth.Principal{ID: "usr_a", Kind: auth.KindHuman, Workspaces: []string{"ws_a"}})
		return c.Next()
	})
	RegisterMemoryControlPlaneRoutes(app.Group("/api/v1"), memory.NewMemoryFallbackStore(), nil)
	for kind, want := range map[string]int{"playbook": 400, "rule": 201} {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/workspaces/ws_a/memories",
			strings.NewReader(`{"scope_kind":"workspace","scope_id":"ws_a","kind":"`+kind+`","title":"t","content":"c"}`))
		req.Header.Set("Content-Type", "application/json")
		resp, err := app.Test(req)
		if err != nil || resp.StatusCode != want {
			t.Errorf("%s: %v %v", kind, resp, err)
		}
	}
}
