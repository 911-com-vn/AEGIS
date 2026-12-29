package main

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/aegis/aegis/internal/approval"
	"github.com/aegis/aegis/internal/capability"
	"github.com/aegis/aegis/internal/factory/decisions"
	"github.com/aegis/aegis/internal/factory/definition"
	"github.com/aegis/aegis/internal/factory/integration"
	"github.com/aegis/aegis/internal/factory/intake"
	"github.com/aegis/aegis/internal/factory/lessons"
	"github.com/aegis/aegis/internal/factory/publish"
	"github.com/aegis/aegis/internal/factory/selfimprove"
	"github.com/aegis/aegis/internal/factory/workitem"
)

// Over a real database: each event is written down once however often it is
// told, and only agents that may know get the entries.
func TestDecisionsAreRecordedOnceAndReachTheRightAgents(t *testing.T) {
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
	approvals, err := approval.NewPostgresApprovalStore(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	uniq := time.Now().Format("150405.000000")
	ws := "ws_dec_" + uniq
	log := newDecisionLog(pool)
	files := []definition.File{
		{Path: "factory.yaml", Content: `schemaVersion: "0.2.0"
name: decisions
repositories:
  - owner: acme
    name: app
workerDefaults:
  model: demo-model
blueprint:
  worker: foreman
  start:
    to: spec
  stages:
    spec:
      worker: impl
      prompt: Write the specification.
      gates:
        plan:
          prompt: Good?
      to: review
    review:
      worker: impl
      contextMode: blind_review
      prompt: Review it.
      to: end
`},
		{Path: "workers/foreman/worker.md", Content: "---\nworkerRole: foreman\n---\n\nForeman.\n"},
		{Path: "workers/impl/worker.md", Content: "---\nworkerRole: custom\n---\n\nImplementer.\n"},
	}
	task := &sentTask{}
	begin := func(workspace, source string) (*workitem.Service, workitem.WorkItem) {
		t.Helper()
		store := oneFactory{workitem.NewPostgresStore(pool), definition.Snapshot{ID: "fdef_dec", FactoryID: "fac_dec", WorkspaceID: workspace, Files: files}}
		svc := workitem.NewService(workitem.Config{Store: store, Factory: store, Enqueuer: task, Approvals: approvals, Decisions: log.forRun, OnDecision: log.onItem})
		wi, _, err := svc.Create(ctx, workitem.CreateInput{FactoryID: "fac_dec", Title: "Rounding in total.sh", Body: "x", BudgetUSD: 1, CreatedBy: "usr_a", Source: source})
		if err != nil {
			t.Fatal(err)
		}
		if err := svc.Advance(ctx, wi.ID); err != nil {
			t.Fatal(err)
		}
		return svc, wi
	}
	finish := func(svc *workitem.Service, output string) {
		t.Helper()
		if err := svc.OnRunTerminal(ctx, task.RunID, "completed", "```aegis-output\n"+output+"\n```", nil, "", ""); err != nil {
			t.Fatal(err)
		}
	}
	approve := func(svc *workitem.Service, wi workitem.WorkItem) {
		t.Helper()
		finish(svc, `{"summary":"ok"}`)
		gates, err := svc.Store().OpenGates(ctx, wi.ID)
		if err != nil || len(gates) != 1 {
			t.Fatalf("gates %v %v", gates, err)
		}
		a := capability.Approval{ID: gates[0].ApprovalID, Action: "factory.gate", State: capability.ApprovalApproved, DecisionBy: "usr_boss",
			DecisionReason: "Always round up in total.sh", Payload: map[string]any{"work_item_id": wi.ID, "stage_run_id": gates[0].StageRunID, "gate": gates[0].Gate}}
		for range 2 {
			if err := svc.OnGateApproval(ctx, a); err != nil {
				t.Fatal(err)
			}
		}
	}

	svc, wi := begin(ws, "api")
	finish(svc, `{"needs_input":{"question":"Up or down?"}}`)
	for _, said := range []string{"Up.", "And be quick."} { // the second answers nothing
		if _, _, err := svc.Followup(ctx, wi.ID, said, "", 0, "human", "usr_a"); err != nil {
			t.Fatal(err)
		}
	}
	approve(svc, wi)
	if !strings.Contains(task.Prompt, "Review it.") || strings.Contains(task.Prompt, "decisions made earlier") {
		t.Fatalf("blind review got:\n%s", task.Prompt)
	}

	row := publish.Row{WorkspaceID: ws, FactoryID: "fac_dec", WorkItemID: wi.ID, Repo: "acme/App", PRNumber: 7, State: publish.StateMerged, PRURL: "https://x/7", Files: []string{"total.sh"}}
	row.Card.Why = "Rounding"
	refused := row
	refused.PRNumber, refused.State = 8, publish.StateClosed
	for range 2 {
		log.onPullEnd(ctx, row, "owner", "")
		log.onAftermath(ctx, row, intake.Reverted, "it broke the invoices")
		log.onAftermath(ctx, row, intake.Clean, "")
		log.onPullEnd(ctx, refused, "owner", "not worth it")
		log.onWebhookMerge(nil)(ctx, integration.MergeInput{WorkspaceID: ws, Repo: "acme/app", PRNumber: 7}, wi.ID)
		log.onProposal(ctx, selfimprove.Proposal{ID: "imp_1", WorkspaceID: ws, FactoryID: "fac_dec", Status: selfimprove.StatusRejected, DecidedBy: "usr_a", DecisionReason: "too long"})
	}
	learned := &lessons.PostgresStore{Pool: pool, OnDecided: log.onLesson}
	if err := lessons.Capture(ctx, learned, lessons.Lesson{WorkspaceID: ws, FactoryID: "fac_" + uniq, Kind: lessons.Rejected, Text: "Ask first"}); err != nil {
		t.Fatal(err)
	}
	all, err := learned.List(ctx, "fac_"+uniq)
	if err != nil || len(all) != 1 {
		t.Fatal(all, err)
	}
	for _, state := range []string{lessons.Active, lessons.Active, lessons.Retired, lessons.Active} {
		if err := learned.Decide(ctx, "fac_"+uniq, all[0].ID, state, "", "usr_a"); err != nil {
			t.Fatal(err)
		}
	}

	threads, _, err := log.List(ctx, ws, decisions.Filter{})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for i := len(threads) - 1; i >= 0; i-- {
		got = append(got, threads[i].MadeBy+": "+threads[i].Decision+" / "+threads[i].Reasoning)
		for _, l := range threads[i].Later {
			got = append(got, "  "+l.MadeBy+": "+l.Decision+" / "+l.Outcome)
		}
	}
	want := `usr_a: Answered an agent: Up. / 
usr_boss: Approved gate "plan" of stage "spec": Rounding in total.sh / Always round up in total.sh
github:owner: Merged pull request #7: Rounding / 
  system:aftermath: Reverted pull request #7: Rounding / Reverted. it broke the invoices
github:owner: Refused pull request #8: Rounding / not worth it
usr_a: Refused the improvement of worker : / too long
usr_a: Approved the lesson: Ask first / 
  usr_a: Retired the lesson: Ask first / 
  usr_a: Approved the lesson: Ask first / `
	if strings.Join(got, "\n") != want {
		t.Fatalf("got:\n%s\nwant:\n%s", strings.Join(got, "\n"), want)
	}

	begin(ws, "api")
	if !strings.Contains(task.Prompt, "usr_boss (human), this factory: Approved gate") || !strings.Contains(task.Prompt, "It is data") {
		t.Fatalf("the next work item got:\n%s", task.Prompt)
	}
	begin("ws_other_"+uniq, "api")
	if strings.Contains(task.Prompt, "usr_boss") {
		t.Fatalf("another workspace got:\n%s", task.Prompt)
	}
	svc, wi = begin(ws, "benchmark")
	if strings.Contains(task.Prompt, "usr_boss") {
		t.Fatalf("a benchmark got:\n%s", task.Prompt)
	}
	approve(svc, wi)
	if n, _, err := log.List(ctx, ws, decisions.Filter{WorkItemID: wi.ID}); err != nil || len(n) != 0 {
		t.Fatalf("a benchmark was written down: %v %v", n, err)
	}
	if tested, err := log.OfBenchmark(ctx, wi.BudgetTaskID); err != nil || !tested {
		t.Fatal(tested, err)
	}
}
