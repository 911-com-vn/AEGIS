package router

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/cluster"
	"github.com/aegis/aegis/internal/runlog"
)

type toolCaller struct {
	who auth.Principal
	app *fiber.App
	reg *MCPRegistry
}

func newToolCaller(t *testing.T) *toolCaller {
	c := &toolCaller{app: fiber.New(), reg: NewMCPRegistry()}
	c.app.Post("/mcp/tools/:name", func(f fiber.Ctx) error {
		status, body := callMCPTool(f, c.who, c.reg, nil, f.Params("name"), f.Body(), "")
		if text, ok := body.(string); ok {
			return f.Status(status).SendString(text)
		}
		return f.Status(status).JSON(body)
	})
	return c
}

func (c *toolCaller) call(t *testing.T, name string, args map[string]any) (int, string) {
	t.Helper()
	raw, _ := json.Marshal(args)
	resp, err := c.app.Test(httptest.NewRequest("POST", "/mcp/tools/"+name, strings.NewReader(string(raw))), fiber.TestConfig{Timeout: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func unwrap(t *testing.T, body string, into any) {
	t.Helper()
	body = strings.TrimSuffix(strings.TrimPrefix(body, "<aegis-untrusted-output>\n"), "\n</aegis-untrusted-output>")
	if err := json.Unmarshal([]byte(body), into); err != nil {
		t.Fatalf("%v: %.300s", err, body)
	}
}

var resultID = regexp.MustCompile(`res_[0-9a-f]{32}`)

func TestLongToolResultsCanBeReadBack(t *testing.T) {
	dsn := os.Getenv("AEGIS_TEST_PG")
	if dsn == "" {
		t.Skip("set AEGIS_TEST_PG to run")
	}
	pool, err := pgxpool.New(t.Context(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	uniq := strings.ReplaceAll(time.Now().Format("150405.000000"), ".", "")
	a, b := "ws_a_"+uniq, "ws_b_"+uniq
	run := func(name string) string { return "run_" + name + uniq }
	runs := cluster.NewRunStateStore()
	runs.SetRecord(cluster.RunRecord{RunID: run("maker"), WorkspaceID: a})
	runs.SetRecord(cluster.RunRecord{RunID: run("child"), WorkspaceID: a, ParentRunID: run("maker")})
	runs.SetRecord(cluster.RunRecord{RunID: run("other"), WorkspaceID: a})
	events := runlog.NewEvents(pool)
	defer events.Close()

	c := newToolCaller(t)
	RegisterToolResultTools(c.reg, ToolResultDeps{Results: &runlog.Results{Pool: pool}, Events: events, Runs: runs})
	var answer any
	c.reg.Register(MCPTool{Name: "big"}, func(context.Context, json.RawMessage) (any, error) { return answer, nil }, false)
	agent := func(runID, ws string) auth.Principal {
		return auth.Principal{ID: "agt_a", Kind: auth.KindAgent, Workspaces: []string{ws}, RunID: runID}
	}
	c.who = agent(run("maker"), a)

	answer = "short"
	if _, body := c.call(t, "big", nil); strings.Contains(body, "[AEGIS") {
		t.Errorf("a short result was changed: %s", body)
	}

	// One line of over 5 MB, with characters of 2, 3 and 4 bytes, and many lines.
	lines := make([]string, 3000)
	for i := range lines {
		lines[i] = fmt.Sprintf("dòng %d", i)
	}
	answer = map[string]any{"blob": strings.Repeat("đo 日本 🚀 \"q\" ", 260_000) + "THE-NEEDLE", "card": "4111 1111 1111 1111", "lines": lines}
	status, preview := c.call(t, "big", map[string]any{"q": 1})
	id := resultID.FindString(preview)
	if status != 200 || id == "" || len([]rune(preview)) > 3000 || !strings.HasPrefix(preview, "<aegis-untrusted-output>\n{") ||
		!strings.Contains(preview, "dòng 2999") || !strings.Contains(preview, "</aegis-untrusted-output>\n[AEGIS: only the start") {
		t.Fatalf("%d %s", status, preview)
	}
	if _, again := c.call(t, "big", map[string]any{"q": 1}); again != preview {
		t.Errorf("a retry got another answer:\n%s", again)
	}
	if _, other := c.call(t, "big", map[string]any{"q": 2}); resultID.FindString(other) == id {
		t.Error("another call got the same ID")
	}
	var want string
	if err := pool.QueryRow(t.Context(), `SELECT convert_from(content, 'UTF8') FROM tool_results WHERE id = $1`, id).Scan(&want); err != nil {
		t.Fatal(err)
	}
	if len(want) < 5<<20 || strings.Contains(want, "4111 1111") {
		t.Errorf("stored %d bytes, or a card number", len(want))
	}
	var whole struct{ Lines []string }
	unwrap(t, want, &whole)
	if len(whole.Lines) != 3000 {
		t.Error("the stored result is not whole")
	}

	c.who = agent(run("child"), a) // may read what its parent was given
	var got strings.Builder
	for line, char := 1, 0; ; {
		var p runlog.Page
		status, body := c.call(t, "aegis_read_result", map[string]any{"result_id": id, "line": line, "char": char})
		if status != 200 || strings.Contains(body, "[AEGIS") {
			t.Fatalf("%d %.300s", status, body)
		}
		unwrap(t, body, &p)
		got.WriteString(p.Text)
		if p.EOF {
			break
		}
		line, char = p.NextLine, p.NextChar
	}
	if got.String() != want {
		t.Errorf("read back %d bytes, want %d", got.Len(), len(want))
	}

	var found struct{ Matches []runlog.Match }
	_, body := c.call(t, "aegis_search_result", map[string]any{"result_id": id, "pattern": "THE-NEED.E"})
	unwrap(t, body, &found)
	if len(found.Matches) != 1 || found.Matches[0].Line != 3 || found.Matches[0].Char < 3_000_000 {
		t.Errorf("%.500s", body)
	}

	for name, who := range map[string]auth.Principal{
		"another run": agent(run("other"), a), "no run": agent("", a), "another workspace": agent(run("maker"), b), "unknown run": agent("run_x", a),
	} {
		c.who = who
		for _, tool := range []string{"aegis_read_result", "aegis_search_result"} {
			if status, body := c.call(t, tool, map[string]any{"result_id": id, "pattern": "a"}); status != 404 {
				t.Errorf("%s, %s: %d %.200s", name, tool, status, body)
			}
		}
	}

	// Without a run, only the caller's own.
	c.who = agent("", a)
	_, preview = c.call(t, "big", nil)
	mine := resultID.FindString(preview)
	if status, _ := c.call(t, "aegis_read_result", map[string]any{"result_id": mine}); status != 200 {
		t.Errorf("own result: %d", status)
	}
	c.who.ID = "agt_b"
	if status, _ := c.call(t, "aegis_read_result", map[string]any{"result_id": mine}); status != 404 {
		t.Errorf("result of another principal: %d", status)
	}
	c.who = agent(run("maker"), a)
	if status, _ := c.call(t, "aegis_read_result", map[string]any{"result_id": mine}); status != 404 {
		t.Errorf("result from outside the run: %d", status)
	}

	// What cannot be kept is said, and the call still works.
	answer = strings.Repeat("x", runlog.MaxResultBytes)
	if status, body := c.call(t, "big", nil); status != 200 || !strings.Contains(body, "NOT kept, because it is over the limit of 8 MB") {
		t.Errorf("%d %.200s", status, body[len(body)-300:])
	}
	if _, err := pool.Exec(t.Context(), `INSERT INTO tool_results (id, workspace_id, run_id, principal_id, tool, content)
		SELECT 'res_full_' || $1 || i, $2, $3, 'agt_a', 'big', convert_to(repeat('x', 8388608), 'UTF8') FROM generate_series(1, 25) i`, uniq, a, run("other")); err != nil {
		t.Fatal(err)
	}
	c.who, answer = agent(run("other"), a), strings.Repeat("y", 30_000)
	if status, body := c.call(t, "big", nil); status != 200 || !strings.Contains(body, "at their limit of 200 MB") {
		t.Errorf("%d %.200s", status, body[len(body)-300:])
	}

	// The retention job removes both kinds by age.
	if _, err := pool.Exec(t.Context(), `UPDATE tool_results SET created_at = NOW() - INTERVAL '8 days' WHERE run_id = $1`, run("other")); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), `INSERT INTO run_events (run_id, event_id, seq, type, streamed, text, created_at)
		VALUES ($1, 'old', 1, 'stdout', false, 'x', NOW() - INTERVAL '8 days'), ($1, 'new', 2, 'stdout', false, 'x', NOW())`, run("other")); err != nil {
		t.Fatal(err)
	}
	deleted, err := NewOpsPGStore(pool).RunRetentionPrune(t.Context(), time.Now())
	if err != nil || deleted["tool_results"] < 25 || deleted["run_events"] < 1 {
		t.Errorf("%v %v", deleted, err)
	}
	var left int
	if err := pool.QueryRow(t.Context(), `SELECT (SELECT count(*) FROM tool_results WHERE id = $1) + (SELECT count(*) FROM run_events WHERE run_id = $2)`,
		id, run("other")).Scan(&left); err != nil || left != 2 {
		t.Errorf("%d rows left, %v", left, err)
	}

	pool.Close()
	if status, body := c.call(t, "big", nil); status != 200 || !strings.HasPrefix(body, "<aegis") || !strings.Contains(body, "NOT kept, because storing it failed") {
		t.Errorf("without a database: %d %s", status, body)
	}
}

func TestLongToolResultWithoutAStore(t *testing.T) {
	c := newToolCaller(t)
	c.who = auth.Principal{ID: "agt_a"}
	c.reg.Register(MCPTool{Name: "big"}, func(context.Context, json.RawMessage) (any, error) { return strings.Repeat("x", 30_000) + "END", nil }, false)
	if status, body := c.call(t, "big", nil); status != 200 || len(body) > 3000 || !strings.Contains(body, "END") || !strings.Contains(body, "NOT kept") {
		t.Errorf("%d %s", status, body)
	}
}
