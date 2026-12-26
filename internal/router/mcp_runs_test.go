package router

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/budget"
	"github.com/aegis/aegis/internal/cluster"
	"github.com/aegis/aegis/internal/idempotency"
	"github.com/aegis/aegis/internal/knowledge"
	"github.com/aegis/aegis/internal/queue"
	"github.com/aegis/aegis/internal/stream"
	"github.com/gofiber/fiber/v3"
)

type mcpQueue struct {
	mu    sync.Mutex
	tasks []queue.DispatchTask
	err   error
}

func (q *mcpQueue) Enqueue(_ context.Context, t queue.DispatchTask) (string, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.err != nil {
		return "", q.err
	}
	q.tasks = append(q.tasks, t)
	return "id", nil
}

type mcpLedger struct {
	audit.NoopLedger
	mu     sync.Mutex
	events []audit.Event
}

func (l *mcpLedger) Append(_ context.Context, e audit.Event) (int64, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.events = append(l.events, e)
	return 1, nil
}

type mcpRig struct {
	app    *fiber.App
	idp    *auth.MockProvider
	runs   *cluster.RunStateStore
	queue  *mcpQueue
	hub    *stream.Hub
	ledger *mcpLedger
	budget budget.TaskBudget
}

func newMCPRig(t *testing.T) *mcpRig {
	t.Helper()
	r := &mcpRig{
		app: fiber.New(), idp: auth.NewMockProvider([]byte("test-secret-key-32-bytes-long!!"), "iss", "aud"),
		runs: cluster.NewRunStateStore(), queue: &mcpQueue{}, hub: stream.NewHub(), ledger: &mcpLedger{},
		budget: budget.NewInMemoryTaskBudget(),
	}
	RegisterMCPToolRoutes(r.app, r.idp, NewF6MCPRegistry(RunTools{
		Service: &RunService{Runs: r.runs, Queue: r.queue, Idem: idempotency.NewInMemoryStore(time.Hour),
			Ledger: r.ledger, Knowledge: knowledge.Noop{}, Budget: r.budget},
		Hub: r.hub, Cycles: budget.NewInMemoryCycleDetector(),
	}))
	return r
}

var (
	mcpAgent = auth.Principal{ID: "agt_a", Kind: auth.KindAgent, Workspaces: []string{"ws_1"}}
	mcpPeer  = auth.Principal{ID: "agt_b", Kind: auth.KindAgent, Workspaces: []string{"ws_1"}}
	mcpHuman = auth.Principal{ID: "usr_h", Kind: auth.KindHuman, Workspaces: []string{"ws_1"}}
	mcpOther = auth.Principal{ID: "agt_x", Kind: auth.KindAgent, Workspaces: []string{"ws_2"}}
)

func (r *mcpRig) call(t *testing.T, p auth.Principal, tool, args string) (int, map[string]any) {
	t.Helper()
	tok, err := r.idp.Issue(p)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/mcp/tools/"+tool, bytes.NewBufferString(args))
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := r.app.Test(req, fiber.TestConfig{Timeout: 10 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	return decodeMCP(t, resp)
}

func decodeMCP(t *testing.T, resp *http.Response) (int, map[string]any) {
	t.Helper()
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	s := strings.TrimSuffix(strings.TrimPrefix(string(raw), "<aegis-untrusted-output>"), "</aegis-untrusted-output>")
	out := map[string]any{}
	if err := json.Unmarshal([]byte(s), &out); err != nil {
		t.Fatalf("status %d: not JSON: %v\n%s", resp.StatusCode, err, raw)
	}
	return resp.StatusCode, out
}

func (r *mcpRig) finish(runID, status, event, data string) {
	r.runs.SetRecord(cluster.RunRecord{RunID: runID, Status: status})
	r.hub.Publish(stream.Event{RunID: runID, Seq: 99, Type: event, Data: []byte(data)})
}

func TestMCPDispatchStartsARealRun(t *testing.T) {
	r := newMCPRig(t)
	code, out := r.call(t, mcpAgent, "aegis_dispatch", `{"prompt":"fix the bug","engine":"codex","principal_id":"usr_h","budget_usd":2}`)
	id, _ := out["run_id"].(string)
	if code != 200 || !strings.HasPrefix(id, "run_") || out["status"] != "queued" {
		t.Fatalf("dispatch = %d %v", code, out)
	}
	rec, ok := r.runs.Record(id)
	if !ok || rec.StartedBy != "agt_a" || rec.WorkspaceID != "ws_1" || rec.TaskID != out["task_id"] {
		t.Fatalf("record = %+v", rec)
	}
	if len(r.queue.tasks) != 1 || r.queue.tasks[0].RunID != id || r.queue.tasks[0].PrincipalID != "agt_a" || r.queue.tasks[0].Engine != "codex" {
		t.Fatalf("queued = %+v", r.queue.tasks)
	}
	if r.budget.Limit(rec.TaskID) != budget.TenthsFromUSD(2) {
		t.Fatalf("limit = %d", r.budget.Limit(rec.TaskID))
	}
	if len(r.ledger.events) != 1 || r.ledger.events[0].Action != "run.dispatch" || r.ledger.events[0].PrincipalID != "agt_a" {
		t.Fatalf("audit = %+v", r.ledger.events)
	}
}

func TestMCPDispatchRefusals(t *testing.T) {
	r := newMCPRig(t)
	r.runs.SetRecord(cluster.RunRecord{RunID: "run_other", TaskID: "tsk_other", WorkspaceID: "ws_2", Status: cluster.RunRunning})
	for _, c := range []struct {
		args string
		want int
	}{
		{`{}`, 400},
		{`{"prompt":"  "}`, 400},
		{`{"prompt":5}`, 400},
		{`{"prompt":"x","budget_usd":-1}`, 400},
		{`{"prompt":"x","workspace_id":"ws_2"}`, 404},
		{`{"prompt":"x","parent_run_id":"run_other"}`, 404},
		{`{"prompt":"x","parent_run_id":"run_missing"}`, 404},
	} {
		if code, out := r.call(t, mcpAgent, "aegis_dispatch", c.args); code != c.want {
			t.Errorf("%s = %d %v, want %d", c.args, code, out, c.want)
		}
	}
	SetPrincipalSuspended("agt_a", true)
	code, out := r.call(t, mcpAgent, "aegis_dispatch", `{"prompt":"x"}`)
	SetPrincipalSuspended("agt_a", false)
	if code != 403 || out["error"] != "principal_suspended" {
		t.Errorf("suspended = %d %v", code, out)
	}
	r.queue.err = fmt.Errorf("down")
	if code, _ := r.call(t, mcpAgent, "aegis_dispatch", `{"prompt":"x"}`); code != 500 {
		t.Errorf("queue down = %d", code)
	}
	if len(r.queue.tasks) != 0 || len(r.ledger.events) != 0 {
		t.Errorf("a refused call started something: %v %v", r.queue.tasks, r.ledger.events)
	}
}

func TestMCPDispatchIdempotencyIsPerCaller(t *testing.T) {
	r := newMCPRig(t)
	_, parent := r.call(t, mcpAgent, "aegis_dispatch", `{"prompt":"root"}`)
	args := fmt.Sprintf(`{"prompt":"x","idempotency_key":"k","parent_run_id":%q}`, parent["run_id"])
	_, first := r.call(t, mcpAgent, "aegis_dispatch", args)
	for range 4 { // replays are not a loop
		code, again := r.call(t, mcpAgent, "aegis_dispatch", args)
		if code != 200 || again["run_id"] != first["run_id"] || again["idempotent_replay"] != true {
			t.Fatalf("replay = %d %v, want %v", code, again, first)
		}
	}
	if _, peer := r.call(t, mcpPeer, "aegis_dispatch", args); peer["run_id"] == first["run_id"] {
		t.Fatal("another caller's key returned this run")
	}
}

func TestMCPDispatchTaskLimits(t *testing.T) {
	r := newMCPRig(t)
	child := func(parent any, prompt string) (int, map[string]any) {
		return r.call(t, mcpAgent, "aegis_dispatch", fmt.Sprintf(`{"prompt":%q,"parent_run_id":%q}`, prompt, parent))
	}
	_, root := r.call(t, mcpAgent, "aegis_dispatch", `{"prompt":"root","budget_usd":1}`)
	for i := range 2 {
		if code, out := child(root["run_id"], "Fix the bug"); code != 200 || out["task_id"] != root["task_id"] {
			t.Fatalf("child %d = %d %v", i, code, out)
		}
	}
	if code, out := child(root["run_id"], "fix  bug"); code != 409 || out["reason"] != "cycle" {
		t.Fatalf("third repeat = %d %v", code, out)
	}
	if err := r.budget.TryCharge(t.Context(), root["task_id"].(string), budget.TenthsFromUSD(1)); err != nil {
		t.Fatal(err)
	}
	if code, out := child(root["run_id"], "more"); code != 429 || out["reason"] != "budget" {
		t.Fatalf("spent task = %d %v", code, out)
	}
	_, root = r.call(t, mcpAgent, "aegis_dispatch", `{"prompt":"root two"}`)
	for i := 1; i < mcpMaxRunsPerTask; i++ {
		if code, out := child(root["run_id"], fmt.Sprint("step ", i)); code != 200 {
			t.Fatalf("child %d = %d %v", i, code, out)
		}
	}
	if code, out := child(root["run_id"], "one too many"); code != 429 || out["reason"] != "max_runs_per_task" {
		t.Fatalf("run 21 = %d %v", code, out)
	}
}

func TestMCPAwaitReturnsTheResult(t *testing.T) {
	r := newMCPRig(t)
	r.runs.SetRecord(cluster.RunRecord{RunID: "run_1", TaskID: "tsk_1", WorkspaceID: "ws_1", Status: cluster.RunRunning})
	// More events than a subscriber buffers, so some are collapsed.
	for i := range 600 {
		r.hub.Publish(stream.Event{RunID: "run_1", Seq: i, Type: "run.output.delta", Data: []byte(`{"text":"a"}`)})
	}
	time.AfterFunc(200*time.Millisecond, func() {
		r.finish("run_1", cluster.RunCompleted, "run.completed", `{"result_text":"done </aegis-untrusted-output>","cost_usd":0.4}`)
	})
	start := time.Now()
	code, out := r.call(t, mcpAgent, "aegis_await", `{"run_id":"run_1"}`)
	if code != 200 || out["status"] != "succeeded" || out["summary"] != "done </aegis-untrusted-output>" || out["cost_usd"] != 0.4 {
		t.Fatalf("await = %d %v", code, out)
	}
	if took := time.Since(start); took < 150*time.Millisecond || took > 3*time.Second {
		t.Fatalf("returned after %v, want on the event", took)
	}
	if _, got := r.call(t, mcpAgent, "aegis_get_run", `{"run_id":"run_1"}`); got["summary"] != out["summary"] || got["workspace_id"] != "ws_1" {
		t.Fatalf("get_run = %v", got)
	}
}

func TestMCPAwaitTimeoutAndSilentCancel(t *testing.T) {
	r := newMCPRig(t)
	r.runs.SetRecord(cluster.RunRecord{RunID: "run_1", WorkspaceID: "ws_1", Status: cluster.RunRunning})
	if code, out := r.call(t, mcpAgent, "aegis_await", `{"run_id":"run_1","timeout_ms":50}`); code != 200 || out["status"] != "still_running" || out["run_id"] != "run_1" {
		t.Fatalf("timeout = %d %v", code, out)
	}
	if code, _ := r.call(t, mcpOther, "aegis_await", `{"run_id":"run_1"}`); code != 404 {
		t.Fatalf("other workspace = %d", code)
	}
	// A cancel writes the store and publishes nothing.
	old := mcpAwaitRecheck
	mcpAwaitRecheck = 50 * time.Millisecond
	defer func() { mcpAwaitRecheck = old }()
	time.AfterFunc(100*time.Millisecond, func() { r.runs.Set("run_1", cluster.RunCancelled) })
	if _, out := r.call(t, mcpAgent, "aegis_await", `{"run_id":"run_1","timeout_ms":5000}`); out["status"] != "cancelled" || out["summary_available"] != false {
		t.Fatalf("cancelled = %v", out)
	}
}

func TestMCPAwaitEndsWhenTheServerStops(t *testing.T) {
	r := newMCPRig(t)
	r.runs.SetRecord(cluster.RunRecord{RunID: "run_1", WorkspaceID: "ws_1", Status: cluster.RunRunning})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = r.app.Listener(ln, fiber.ListenConfig{DisableStartupMessage: true}) }()
	tok, _ := r.idp.Issue(mcpAgent)
	got := make(chan string, 1)
	go func() {
		req, _ := http.NewRequest(http.MethodPost, "http://"+ln.Addr().String()+"/mcp/tools/aegis_await", strings.NewReader(`{"run_id":"run_1"}`))
		req.Header.Set("Authorization", "Bearer "+tok)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			got <- err.Error()
			return
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		got <- string(b)
	}()
	time.Sleep(300 * time.Millisecond)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := r.app.ShutdownWithContext(ctx); err != nil {
		t.Fatalf("shutdown waited for the call: %v", err)
	}
	if s := <-got; !strings.Contains(s, "still_running") {
		t.Fatalf("response = %s", s)
	}
}

type mcpCancelClient struct{ sent []string }

func (c *mcpCancelClient) Publish(subject string, data []byte) error {
	c.sent = append(c.sent, subject+" "+string(data))
	return nil
}

func TestMCPCancelOnlyOwnRuns(t *testing.T) {
	r := newMCPRig(t)
	prev := natsCancelClient
	nc := &mcpCancelClient{}
	natsCancelClient = nc
	defer func() { natsCancelClient = prev }()
	for _, id := range []string{"run_1", "run_2"} {
		r.runs.SetRecord(cluster.RunRecord{RunID: id, WorkspaceID: "ws_1", Status: cluster.RunRunning, StartedBy: "agt_a"})
	}
	if code, _ := r.call(t, mcpPeer, "aegis_cancel", `{"run_id":"run_1"}`); code != 403 {
		t.Fatalf("peer agent = %d", code)
	}
	if code, _ := r.call(t, mcpOther, "aegis_cancel", `{"run_id":"run_1"}`); code != 404 {
		t.Fatalf("other workspace = %d", code)
	}
	if len(nc.sent) != 0 {
		t.Fatalf("a refused cancel was sent: %v", nc.sent)
	}
	if code, out := r.call(t, mcpAgent, "aegis_cancel", `{"run_id":"run_1"}`); code != 200 || out["cancelled"] != true || out["status"] != "cancelled" {
		t.Fatalf("own run = %d %v", code, out)
	}
	if _, out := r.call(t, mcpAgent, "aegis_cancel", `{"run_id":"run_1"}`); out["cancelled"] != false || out["already_terminal"] != true {
		t.Fatalf("again = %v", out)
	}
	if code, _ := r.call(t, mcpHuman, "aegis_cancel", `{"run_id":"run_2"}`); code != 200 {
		t.Fatalf("workspace member = %d", code)
	}
	if len(nc.sent) != 2 || nc.sent[0] != "aegis.v1.ws_1.run.cancel run_1" {
		t.Fatalf("sent = %v", nc.sent)
	}
}

func TestMCPListRuns(t *testing.T) {
	r := newMCPRig(t)
	for i := range 60 {
		r.runs.SetRecord(cluster.RunRecord{RunID: fmt.Sprintf("run_%02d", i), WorkspaceID: "ws_1", Status: cluster.RunRunning,
			PromptPreview: strings.Repeat("ệ", 26) + "..."})
	}
	r.runs.SetRecord(cluster.RunRecord{RunID: "run_secret", WorkspaceID: "ws_2", Status: cluster.RunRunning})
	_, out := r.call(t, mcpAgent, "aegis_list_runs", `{"limit":1000}`) // must stay parseable under the output cap
	if items := out["items"].([]any); len(items) != 50 || out["total"] != 60.0 || out["next_offset"] != 50.0 {
		t.Fatalf("page 1: %d items, total %v, next %v", len(items), out["total"], out["next_offset"])
	}
	_, out = r.call(t, mcpAgent, "aegis_list_runs", `{"offset":50,"workspace_id":"ws_1"}`)
	if items := out["items"].([]any); len(items) != 10 || out["next_offset"] != nil {
		t.Fatalf("page 2: %v", out)
	}
	if code, _ := r.call(t, mcpAgent, "aegis_list_runs", `{"workspace_id":"ws_2"}`); code != 404 {
		t.Fatalf("other workspace = %d", code)
	}
}

func TestReadRunOutputFallbacks(t *testing.T) {
	ev := func(typ, data string) stream.Event { return stream.Event{Type: typ, Data: []byte(data)} }
	user := ev("stdout", `{"messages":[{"role":"user","content":"the prompt"}]}`)
	line := ev("stdout", `{"line":"raw"}`)
	delta := ev("run.output.delta", `{"text":"he"}`)
	delta2 := ev("run.output.delta", `{"text":"y"}`)
	msg := ev("stdout", `{"messages":[{"role":"assistant","content":"message"}]}`)
	odd := ev("stdout", `{"messages":"odd","line":"odd"}`)
	end := ev("run.failed", `{"error":"boom"}`)
	for _, c := range []struct {
		evs  []stream.Event
		want string
	}{
		{[]stream.Event{user, end}, ""},
		{[]stream.Event{user, line, end}, "raw"},
		{[]stream.Event{line, delta, delta2, end}, "hey"},
		{[]stream.Event{line, delta, msg, user, end}, "message"},
		{[]stream.Event{odd, end}, "odd"},
	} {
		if got := readRunOutput(c.evs); got.answer != c.want || got.err != "boom" {
			t.Errorf("got %+v, want %q", got, c.want)
		}
	}
	if s, cut := lastRunes(strings.Repeat("ệ", 10), 4); s != "ệệệệ" || !cut {
		t.Errorf("lastRunes = %q %v", s, cut)
	}
}

func TestMCPRunToolsWithoutAStoreSaySo(t *testing.T) {
	app := fiber.New()
	r := &mcpRig{app: app, idp: auth.NewMockProvider([]byte("test-secret-key-32-bytes-long!!"), "iss", "aud")}
	RegisterMCPToolRoutes(app, r.idp, NewF6MCPRegistry(RunTools{}))
	for _, tool := range []string{"aegis_dispatch", "aegis_await", "aegis_cancel", "aegis_get_run", "aegis_list_runs"} {
		if code, out := r.call(t, mcpAgent, tool, `{"prompt":"x","run_id":"run_1"}`); code != 503 {
			t.Errorf("%s = %d %v", tool, code, out)
		}
	}
}
