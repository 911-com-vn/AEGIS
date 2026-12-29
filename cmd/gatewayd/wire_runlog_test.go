package main

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/cluster"
	"github.com/aegis/aegis/internal/factory/definition"
	"github.com/aegis/aegis/internal/factory/workitem"
	"github.com/aegis/aegis/internal/router"
	"github.com/aegis/aegis/internal/runlog"
)

// Over a real database, with the real driver: the second stage finds a value
// that the summary of the first left out, a blind reviewer is refused, and no
// run sees the work of another item.
func TestSearchHistoryOfTheOwnWorkItem(t *testing.T) {
	dsn := os.Getenv("AEGIS_TEST_PG")
	if dsn == "" {
		t.Skip("set AEGIS_TEST_PG to run")
	}
	ctx := t.Context()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	uniq := time.Now().Format("150405.000000")
	ws := "ws_hist_" + uniq
	store := oneFactory{workitem.NewPostgresStore(pool), definition.Snapshot{ID: "fdef_hist", FactoryID: "fac_hist", WorkspaceID: ws, Files: []definition.File{
		{Path: "factory.yaml", Content: `schemaVersion: "0.2.0"
name: hist
repositories:
  - owner: acme
    name: app
workerDefaults:
  model: demo-model
blueprint:
  worker: foreman
  start:
    to: measure
  stages:
    measure:
      worker: impl
      prompt: Measure.
      to: use
    use:
      worker: impl
      prompt: Use it.
      to: review
    review:
      worker: review
      prompt: Review.
      to: end
`},
		{Path: "workers/foreman/worker.md", Content: "---\nworkerRole: foreman\n---\n\nForeman.\n"},
		{Path: "workers/impl/worker.md", Content: "---\nworkerRole: custom\n---\n\nImplementer.\n"},
		{Path: "workers/review/worker.md", Content: "---\nworkerRole: review\nx-aegis:\n  profile: readonly\n  contextMode: blind_review\n---\n\nReviewer.\n"},
	}}}

	runs, err := cluster.NewPostgresRunStore(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer runs.Close()
	events := runlog.NewEvents(pool)
	defer func() { events.Close() }()
	stored := func() { // Close writes what waits
		events.Close()
		events = runlog.NewEvents(pool)
	}
	search := func(runID, args string) string {
		t.Helper()
		reg := router.NewMCPRegistry()
		router.RegisterToolResultTools(reg, router.ToolResultDeps{Results: &runlog.Results{Pool: pool}, Events: events, Runs: runs})
		p := auth.Principal{ID: "agt_a", Kind: auth.KindAgent, Workspaces: []string{ws}, RunID: runID}
		out, err := reg.Dispatch(auth.WithPrincipal(ctx, p), "aegis_search_history", json.RawMessage(args))
		if err != nil {
			return "error: " + err.Error()
		}
		b, _ := json.Marshal(out)
		return string(b)
	}

	task := &sentTask{}
	svc := workitem.NewService(workitem.Config{Store: store, Factory: store, Enqueuer: task,
		RunRecorder: func(runID, taskID, workspaceID, lane, preview, startedBy string) {
			runs.SetRecord(cluster.RunRecord{RunID: runID, TaskID: taskID, WorkspaceID: workspaceID, Status: cluster.RunRunning})
		}})
	start := func() (string, string) {
		t.Helper()
		wi, _, err := svc.Create(ctx, workitem.CreateInput{FactoryID: "fac_hist", Title: "Measure it", Body: "PERSON-SAID-42", BudgetUSD: 1, CreatedBy: "usr_a", Source: "api"})
		if err != nil {
			t.Fatal(err)
		}
		if err := svc.Advance(ctx, wi.ID); err != nil {
			t.Fatal(err)
		}
		return wi.ID, task.RunID
	}
	// finish ends a stage and returns the run of the next one.
	finish := func(item, runID string) string {
		t.Helper()
		if err := svc.OnRunTerminal(ctx, runID, "completed", "```aegis-output\n"+`{"summary":"measured"}`+"\n```", nil, "", ""); err != nil {
			t.Fatal(err)
		}
		for i := 0; i < 5 && task.RunID == runID; i++ {
			if err := svc.Advance(ctx, item); err != nil {
				t.Fatal(err)
			}
		}
		if task.RunID == runID {
			wi, _ := svc.Get(ctx, item)
			t.Fatalf("no next stage: %+v", wi)
		}
		return task.RunID
	}
	add := func(runID, id, typ, data string, seq int64) { events.Add(runID, id, typ, seq, []byte(data)) }

	_, foreign := start()
	add(foreign, "e1", "stdout", `{"line":"FOREIGN latency is 999"}`, 1)
	item, measure := start()
	add(measure, "e1", "run.tool.invoked", `{"tool":"Bash","input":"bench --run"}`, 1)
	add(measure, "e2", "run.output.delta", `{"text":"the exact latency is 12"}`, 2) // cut in the value
	add(measure, "e3", "run.output.delta", `{"text":"7.318 ms, key sk-abcdefghijklmnop1234"}`, 3)
	add(measure, "e3", "run.output.delta", `{"text":"delivered twice"}`, 3)
	add(measure, "e4", "completed", `{"harness_verify":{"hidden_ok":true}}`, 4)
	stored()

	use := finish(item, measure)
	if strings.Contains(task.Prompt, "127.318") {
		t.Fatal("the prompt holds the value: this test shows nothing")
	}
	got := search(use, `{"pattern":"latency is [0-9.]+"}`)
	if !strings.Contains(got, "127.318 ms") || !strings.Contains(got, measure) || !strings.Contains(got, `"stage":"measure"`) || !strings.Contains(got, "[tool] Bash bench") {
		t.Errorf("the lost value: %s", got)
	}
	for _, bad := range []string{"FOREIGN", "sk-abc", "twice", "hidden_ok"} {
		if got := search(use, `{"pattern":"`+bad+`"}`); !strings.Contains(got, `"matches":[]`) {
			t.Errorf("%s: %s", bad, got)
		}
	}
	if got := search(use, `{"pattern":"PERSON-SAID"}`); !strings.Contains(got, "PERSON-SAID-42") {
		t.Errorf("the request: %s", got)
	}
	if got := search(use, `{"pattern":".","run_id":"`+foreign+`"}`); got != "error: that run is not part of your work" {
		t.Errorf("a run of another item: %s", got)
	}

	// A run an agent started belongs to the item, and is as blind as its parent.
	child := func(parent string) string {
		id := parent + "_child"
		runs.SetRecord(cluster.RunRecord{RunID: id, ParentRunID: parent, WorkspaceID: ws, Status: cluster.RunRunning})
		return id
	}
	if got := search(child(use), `{"pattern":"latency is"}`); !strings.Contains(got, "127.318") {
		t.Errorf("child: %s", got)
	}
	review := finish(item, use)
	for _, id := range []string{review, child(review)} {
		if got := search(id, `{"pattern":"."}`); got != "error: not available in a blind review" {
			t.Errorf("blind review: %s", got)
		}
	}
	if _, err := pool.Exec(ctx, `UPDATE stage_runs SET context_mode = NULL WHERE run_id = $1`, use); err != nil {
		t.Fatal(err)
	}
	if got := search(use, `{"pattern":"."}`); !strings.HasPrefix(got, "error") {
		t.Errorf("a stage of unknown mode: %s", got)
	}

	// Outside a factory: the runs that share a root, and nobody without a run.
	for id, parent := range map[string]string{"run_solo" + uniq: "", "run_kid" + uniq: "run_solo" + uniq, "run_loner" + uniq: ""} {
		runs.SetRecord(cluster.RunRecord{RunID: id, ParentRunID: parent, WorkspaceID: ws, Status: cluster.RunRunning})
		add(id, "e1", "stdout", `{"line":"I am `+id+`"}`, 1)
	}
	stored()
	got = search("run_solo"+uniq, `{"pattern":"I am"}`)
	if !strings.Contains(got, "I am run_solo") || !strings.Contains(got, "I am run_kid") || strings.Contains(got, "loner") {
		t.Errorf("own tree: %s", got)
	}
	if got := search("", `{"pattern":"I am"}`); !strings.HasPrefix(got, "error") {
		t.Errorf("no run: %s", got)
	}

	// Over the limit of a run, the answer says that something is missing.
	for i := range 40 {
		raw, _ := json.Marshal(map[string]string{"line": strings.Repeat("x", 250_000)})
		events.Add("run_loner"+uniq, "big"+string(rune('a'+i)), "stdout", int64(i+2), raw)
	}
	stored()
	var kept int64
	if err := pool.QueryRow(ctx, `SELECT SUM(octet_length(text)) FROM run_events WHERE run_id = $1`, "run_loner"+uniq).Scan(&kept); err != nil || kept > 9<<20 {
		t.Errorf("%d bytes kept, %v", kept, err)
	}
	if got := search("run_loner"+uniq, `{"pattern":"I am"}`); !strings.Contains(got, "not every event was kept") {
		t.Errorf("gap: %.300s", got)
	}
}
