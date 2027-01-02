package workitem

import (
	"context"
	"fmt"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/aegis/aegis/internal/factory/definition"
)

type memQuota struct{ reports map[string]EngineReport }

func (q *memQuota) Report(_ context.Context, item, engine string) (EngineReport, error) {
	return q.reports[item+"|"+engine], nil
}

func (q *memQuota) SaveReport(_ context.Context, r EngineReport) error {
	q.reports[r.WorkItemID+"|"+r.Engine] = r
	return nil
}

func (q *memQuota) OutUntil(_ context.Context, ws, item, engine string, now time.Time) (time.Time, error) {
	var own time.Time
	var all []time.Time
	for _, r := range q.reports {
		if r.WorkspaceID != ws || (engine != "" && r.Engine != engine) || !r.Until.After(now) {
			continue
		}
		all = append(all, r.Until)
		if r.WorkItemID == item && r.Until.After(own) {
			own = r.Until
		}
	}
	if len(all) > 1 {
		slices.SortFunc(all, func(a, b time.Time) int { return b.Compare(a) })
		if all[1].After(own) {
			own = all[1]
		}
	}
	return own, nil
}

func (q *memQuota) HasUnknownReset(_ context.Context, ws, engine string, now time.Time) (bool, error) {
	for _, r := range q.reports {
		if r.WorkspaceID == ws && r.Engine == engine && r.Until.After(now) && !r.ResetKnown {
			return true, nil
		}
	}
	return false, nil
}

func (q *memQuota) Clear(_ context.Context, ws, engine string) (bool, error) {
	cleared := false
	for k, r := range q.reports {
		if r.WorkspaceID == ws && r.Engine == engine {
			delete(q.reports, k)
			cleared = true
		}
	}
	return cleared, nil
}

// workerEngines gives each worker an engine, and prepares like no resolver does.
type workerEngines map[string]string

func (w workerEngines) EngineFor(_ context.Context, req StageRequest) (string, error) {
	return w[req.StageSpec.Worker], nil
}

func (w workerEngines) Prepare(_ context.Context, req StageRequest) (PreparedInvocation, error) {
	return PreparedInvocation{Prompt: req.StageSpec.Prompt, Engine: w[req.StageSpec.Worker]}, nil
}

type quotaHarness struct {
	*wifHarness
	t     *testing.T
	now   time.Time
	quota *memQuota
}

func newQuotaHarness(t *testing.T, files map[string]string) *quotaHarness {
	h := &quotaHarness{wifHarness: wifNewHarness(t, files), t: t, quota: &memQuota{reports: map[string]EngineReport{}}}
	h.now = h.svc.cfg.Now()
	h.svc.cfg.Now = func() time.Time { return h.now }
	h.svc.cfg.Quota = h.quota
	h.svc.cfg.Resolver = workerEngines{"foreman": "claude", "impl": "codex"}
	h.advance()
	return h
}

func (h *quotaHarness) advance() {
	h.t.Helper()
	if err := h.svc.Advance(context.Background(), h.wi.ID); err != nil {
		h.t.Fatal(err)
	}
}

func (h *quotaHarness) item() WorkItem {
	h.t.Helper()
	wi, err := h.svc.Get(context.Background(), h.wi.ID)
	if err != nil {
		h.t.Fatal(err)
	}
	return wi
}

func (h *quotaHarness) runs() int { return len(h.enqueuer.recorded()) }

// end ends the newest run.
func (h *quotaHarness) end(state, text string, out map[string]any, code, msg string) {
	h.t.Helper()
	tasks := h.enqueuer.recorded()
	if err := h.svc.OnRunTerminal(context.Background(), tasks[len(tasks)-1].RunID, state, text, out, code, msg); err != nil {
		h.t.Fatal(err)
	}
}

func (h *quotaHarness) outOfQuota(engine, resetsAt string) {
	h.t.Helper()
	h.end("failed", "", QuotaOutput(engine, resetsAt), ErrProviderQuota, "agent_failure: You've hit your limit")
}

func TestStageWaitsForQuotaAndGoesOnByItself(t *testing.T) {
	h := newQuotaHarness(t, wifBlueprintFiles())
	// Far more often than a stage may fail or start.
	for i := 1; i <= 2*maxStageEntries; i++ {
		h.outOfQuota("claude", h.now.Add(2*time.Hour).Format(time.RFC3339))
		if h.runs() != i || h.item().State != StateRunning {
			t.Fatalf("failure %d: %d runs, state %s: it must wait", i, h.runs(), h.item().State)
		}
		h.now = h.now.Add(2*time.Hour - time.Second)
		h.advance()
		if h.runs() != i {
			t.Fatalf("failure %d: started before the limit reset", i)
		}
		h.now = h.now.Add(time.Second)
		h.advance()
		if h.runs() != i+1 {
			t.Fatalf("failure %d: did not start again", i)
		}
	}
	// The usual allowance of failures is still there, whole.
	h.end("failed", "", nil, "run_failed", "flaky one here")
	h.end("failed", "", nil, "run_failed", "flaky two there")
	if wi := h.item(); wi.State != StateRunning || wi.Result[pendingKey] != nil {
		t.Fatalf("state = %s, result = %v", wi.State, wi.Result)
	}
	h.end("completed", "done", nil, "", "")
	if last := h.enqueuer.recorded()[h.runs()-1]; last.Context["stage"] != "implement" {
		t.Fatalf("the next stage is %v", last.Context["stage"])
	}
}

func TestQuotaWaitIsBoundedAndNeverTight(t *testing.T) {
	h := newQuotaHarness(t, wifBlueprintFiles())
	start := h.now
	for h.item().State == StateRunning {
		if h.runs() > 500 {
			t.Fatal("it waits for ever")
		}
		// The provider keeps naming a time that is nearly over.
		h.outOfQuota("claude", h.now.Add(time.Second).Format(time.RFC3339))
		if p := svcPending(h.item()); p != nil {
			h.now = *p.Until
			h.advance()
		}
	}
	if waited := h.now.Sub(start); waited > maxQuotaWait || waited < maxQuotaWait-2*time.Hour {
		t.Errorf("waited %s", waited)
	}
	if h.runs() > 8*24+10 {
		t.Errorf("%d runs in 8 days", h.runs())
	}
	events := h.store.eventsFor(h.wi.ID)
	last := events[len(events)-1]
	if h.item().State != StateAwaitingHuman || last.Payload["reason"] != ReasonQuotaGaveUp || last.Payload["engine"] != "claude" {
		t.Errorf("state = %s, last event = %v", h.item().State, last.Payload)
	}
}

func TestImpossibleResetTimesMeanOneHour(t *testing.T) {
	for _, resets := range []string{"", "soon", "2020-01-01T00:00:00Z", "2099-01-01T00:00:00Z"} {
		h := newQuotaHarness(t, wifBlueprintFiles())
		h.outOfQuota("claude", resets)
		if p := svcPending(h.item()); p == nil || !p.Until.Equal(h.now.Add(time.Hour)) {
			t.Errorf("%q: %+v", resets, p)
		}
	}
}

func TestOneItemCannotStopTheOthersButTwoCan(t *testing.T) {
	h := newQuotaHarness(t, wifBlueprintFiles())
	ctx := context.Background()
	h.outOfQuota("claude", h.now.Add(7*24*time.Hour).Format(time.RFC3339))
	add := func(key string) string {
		wi, _, err := h.svc.Create(ctx, CreateInput{FactoryID: wifFactoryID, Title: key, Body: "x", IdempotencyKey: key, BudgetUSD: 5, CreatedBy: "usr_alice", ActorType: "human"})
		if err != nil {
			t.Fatal(err)
		}
		if err := h.svc.Advance(ctx, wi.ID); err != nil {
			t.Fatal(err)
		}
		return wi.ID
	}
	add("second")
	if why := h.svc.StartHold(ctx, wifFactoryID, ""); h.runs() != 2 || why != "" {
		t.Fatalf("one report held others: %d runs, %q", h.runs(), why)
	}
	h.outOfQuota("claude", h.now.Add(2*time.Hour).Format(time.RFC3339))
	third := add("third")
	if why := h.svc.StartHold(ctx, wifFactoryID, ""); h.runs() != 2 || why == "" {
		t.Fatalf("two reports did not hold: %d runs, %q", h.runs(), why)
	}
	// The scan starts at a stage of the other engine.
	if why := h.svc.StartHold(ctx, wifFactoryID, "implement"); why != "" {
		t.Errorf("a stage on codex is held: %s", why)
	}
	// They agree on two hours only, whatever the first one said.
	h.now = h.now.Add(2 * time.Hour)
	if err := h.svc.Advance(ctx, third); err != nil || h.runs() != 3 {
		t.Fatalf("%d runs, err = %v", h.runs(), err)
	}
	h.end("completed", "done", nil, "", "")
	if last := h.enqueuer.recorded()[h.runs()-1]; h.runs() != 4 || last.Engine != "codex" {
		t.Fatalf("the stage on codex did not start: %d runs, %+v", h.runs(), last.Context)
	}
}

func TestForemanTurnWaitsForQuota(t *testing.T) {
	h := newQuotaHarness(t, wifConditionalFiles())
	h.end("completed", "done", nil, "", "")
	h.outOfQuota("claude", "")
	if h.runs() != 2 || h.item().State != StateRunning {
		t.Fatalf("%d runs, state %s", h.runs(), h.item().State)
	}
	h.now = h.now.Add(time.Hour)
	h.advance()
	if a, b := h.enqueuer.recorded()[1], h.enqueuer.recorded()[h.runs()-1]; h.runs() != 3 || a.Prompt != b.Prompt {
		t.Fatalf("%d runs; the turn is not the same:\n%s", h.runs(), b.Prompt)
	}
	h.end("completed", wifDecision(`{"action":"advance","to":"review","rule_index":1,"why":"ok"}`), nil, "", "")
	if last := h.enqueuer.recorded()[h.runs()-1]; last.Context["stage"] != "review" {
		t.Fatalf("stage = %v", last.Context["stage"])
	}
}

func TestTournamentWithoutQuotaIsHeldAgain(t *testing.T) {
	files := wifBlueprintFiles()
	files["factory.yaml"] = `schemaVersion: "0.2.0"
name: Tournament
repositories:
  - owner: acme
    name: demo-app
workerDefaults:
  model: demo-model
blueprint:
  worker: foreman
  start:
    to: implement
  stages:
    implement:
      worker: impl
      prompt: Implement it.
      x-aegis:
        bestOf: 2
        verify:
          commands: ["go test ./..."]
      to: end
`
	h := newQuotaHarness(t, files)
	for round := 1; round <= 2*maxStageEntries; round++ {
		if h.runs() != 2*round {
			t.Fatalf("round %d: %d runs, state %s", round, h.runs(), h.item().State)
		}
		for _, task := range h.enqueuer.recorded()[2*round-2:] {
			if err := h.svc.OnRunTerminal(context.Background(), task.RunID, "failed", "", QuotaOutput("codex", ""), ErrProviderQuota, "limit"); err != nil {
				t.Fatal(err)
			}
		}
		h.now = h.now.Add(time.Hour)
		h.advance()
	}
}

// Used to go on to the next stage as if the failed one had succeeded.
func TestRetryWhilePausedIsKept(t *testing.T) {
	h, ctx := resilienceStart(t)
	pause := func(on bool) {
		f := h.store.factories[wifFactoryID]
		f.Paused = on
		h.store.addFactory(f)
	}
	pause(true)
	if err := h.svc.OnRunTerminal(ctx, h.enqueuer.recorded()[0].RunID, "failed", "", nil, "run_failed", "flaky"); err != nil {
		t.Fatal(err)
	}
	for _, paused := range []bool{true, false} {
		pause(paused)
		if err := h.svc.Advance(ctx, h.wi.ID); err != nil {
			t.Fatal(err)
		}
	}
	tasks := h.enqueuer.recorded()
	if len(tasks) != 2 || tasks[1].Context["stage"] != "spec" {
		t.Fatalf("%d runs, the last is %v", len(tasks), tasks[len(tasks)-1].Context["stage"])
	}
}

func TestPostgresQuota(t *testing.T) {
	dsn := os.Getenv("AEGIS_TEST_PG")
	if dsn == "" {
		dsn = os.Getenv("AEGIS_PG_DSN")
	}
	if dsn == "" {
		t.Skip("AEGIS_TEST_PG / AEGIS_PG_DSN not set")
	}
	ctx := t.Context()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	mem := wifNewHarness(t, wifBlueprintFiles())
	ws := fmt.Sprintf("ws_quota_%d", time.Now().UnixNano())
	now := time.Now()
	enq := &wifEnqueuer{}
	store := pgWithSnapshots{NewPostgresStore(pool), mem.store}
	quota := PostgresQuota{Pool: pool}
	svc := NewService(Config{Store: store, Enqueuer: enq, Quota: quota, Resolver: workerEngines{"foreman": "claude", "impl": "codex"}, Now: func() time.Time { return now }})
	snap := mem.store.snapshots[wifSnapshotID]
	snap.WorkspaceID = ws
	mem.store.addSnapshot(snap)
	var ids []string
	add := func() {
		t.Helper()
		wi, _, err := store.CreateIdempotent(ctx, WorkItem{FactoryID: wifFactoryID, WorkspaceID: ws, DefinitionSnapshotID: wifSnapshotID,
			Source: "api", Title: "Quota", Body: "x", CreatedBy: "usr_test"})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, wi.ID)
		if err := svc.Advance(ctx, wi.ID); err != nil {
			t.Fatal(err)
		}
	}
	defer func() {
		_, _ = pool.Exec(context.Background(), `UPDATE work_items SET state = 'cancelled' WHERE workspace_id = $1`, ws)
	}()
	fail := func(i int, resets time.Time) {
		t.Helper()
		if err := svc.OnRunTerminal(ctx, enq.recorded()[i].RunID, "failed", "", QuotaOutput("claude", resets.Format(time.RFC3339)), ErrProviderQuota, "You've hit your limit"); err != nil {
			t.Fatal(err)
		}
	}
	outage := func() EngineOutage {
		t.Helper()
		out, err := quota.Outages(ctx, ws)
		if err != nil || len(out) != 1 {
			t.Fatalf("outages = %v, err = %v", out, err)
		}
		return out[0]
	}
	due := func() (n int) {
		t.Helper()
		all, err := store.TickCandidates(ctx, 1000)
		if err != nil {
			t.Fatal(err)
		}
		for _, wi := range all {
			if slices.Contains(ids, wi.ID) {
				n++
			}
		}
		return n
	}

	add()
	fail(0, now.Add(5*24*time.Hour))
	if o := outage(); o.Confirmed || !o.ResetKnown || o.Waiting != 1 || o.Engine != "claude" {
		t.Errorf("one report: %+v", o)
	}
	if n, err := store.StageRunCount(ctx, ids[0]); err != nil || n != 0 || due() != 0 {
		t.Errorf("%d runs counted, %d due, err = %v", n, due(), err)
	}
	add()
	if len(enq.recorded()) != 2 {
		t.Fatalf("the second item did not start")
	}
	fail(1, now.Add(2*time.Hour))
	add()
	if o := outage(); !o.Confirmed || o.Until.Sub(now).Round(time.Minute) != 2*time.Hour || o.Waiting != 3 || len(enq.recorded()) != 2 {
		t.Errorf("two reports: %+v, %d runs", o, len(enq.recorded()))
	}

	if ok, err := quota.Clear(ctx, "ws_other", "claude"); ok || err != nil {
		t.Errorf("cleared in another workspace: %v %v", ok, err)
	}
	if ok, err := quota.Clear(ctx, ws, "claude"); !ok || err != nil {
		t.Fatalf("clear: %v %v", ok, err)
	}
	if due() != 3 {
		t.Errorf("%d items due after the clearing", due())
	}
	for _, id := range ids {
		if err := svc.Advance(ctx, id); err != nil {
			t.Fatal(err)
		}
	}
	if len(enq.recorded()) != 5 {
		t.Errorf("%d runs after the clearing, want 5", len(enq.recorded()))
	}
}

func TestTickProbesUnknownResetAndResumesEarly(t *testing.T) {
	h := newQuotaHarness(t, wifBlueprintFiles())
	var probeCalls int
	probeResult := false
	h.svc.cfg.QuotaProbe = func(_ context.Context, ws, engine string) bool {
		probeCalls++
		return probeResult
	}

	// 1. reset_known=false (provider returned no resets_at) -> deferred 1h, NextLook in 10m.
	h.outOfQuota("claude", "")
	if h.runs() != 1 || h.item().Result["deferred"] != ReasonEngineQuota {
		t.Fatalf("expected deferred after unknown-reset 429: runs=%d res=%v", h.runs(), h.item().Result)
	}

	// Before NextLook (9m59s): Tick must NOT probe.
	h.now = h.now.Add(quotaLookEvery - time.Second)
	if err := h.svc.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if probeCalls != 0 || h.runs() != 1 {
		t.Fatalf("before NextLook: probeCalls=%d runs=%d, want 0 and 1", probeCalls, h.runs())
	}

	// At NextLook (10m) with probeResult=false: probe runs once, item stays deferred.
	h.now = h.now.Add(2 * time.Second)
	if err := h.svc.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if probeCalls != 1 || h.runs() != 1 {
		t.Fatalf("first probe (still 429): probeCalls=%d runs=%d, want 1 and 1", probeCalls, h.runs())
	}

	// Next 10m window with probeResult=true (operator unlocked quota early!):
	// Tick clears cooldown and immediately resumes the run ~40m before the 1h until.
	probeResult = true
	h.now = h.now.Add(quotaLookEvery + time.Second)
	if err := h.svc.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if probeCalls != 2 || h.runs() != 2 {
		t.Fatalf("recovered probe: probeCalls=%d runs=%d, want 2 and 2", probeCalls, h.runs())
	}

	// 2. reset_known=true (provider gave explicit resets_at): Tick must NOT probe.
	probeCalls = 0
	h.outOfQuota("claude", h.now.Add(2*time.Hour).Format(time.RFC3339))
	h.now = h.now.Add(quotaLookEvery + time.Second)
	if err := h.svc.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if probeCalls != 0 || h.runs() != 2 {
		t.Fatalf("reset_known=true must skip probe: probeCalls=%d runs=%d, want 0 and 2", probeCalls, h.runs())
	}
}

// pgWithSnapshots keeps the definition in memory.
type pgWithSnapshots struct {
	*PostgresStore
	defs *wifStore
}

func (s pgWithSnapshots) Snapshot(ctx context.Context, id string) (definition.Snapshot, error) {
	return s.defs.Snapshot(ctx, id)
}
