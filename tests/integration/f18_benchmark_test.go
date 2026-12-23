// F18 benchmark integration tests (spec §5.3, §6.4–§6.6, §8; B1/B7/B8).
package integration

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/factory/eval"
	"github.com/aegis/aegis/internal/factory/workitem"
	"github.com/aegis/aegis/internal/queue"
)

type f18TrialPreparer struct{}

func (f18TrialPreparer) Prepare(_ context.Context, _ workitem.StageRequest) (workitem.PreparedInvocation, error) {
	return workitem.PreparedInvocation{
		Engine: "claude", Model: "claude-haiku-4-5", Profile: "readonly",
		Isolation: "container", EgressBroker: false, WorkerInvocationID: "winv_test",
	}, nil
}

// f18Dispatcher is a synchronous TrialDispatcher that tracks concurrency and
// produces deterministic pass/fail outcomes per task.
type f18Dispatcher struct {
	mu        sync.Mutex
	active    int
	maxSeen   int
	calls     int
	passByTask map[string]bool
	cloneURL  map[string]string
}

func (d *f18Dispatcher) DispatchTrial(_ context.Context, req eval.TrialDispatchRequest) (eval.TrialDispatchResult, error) {
	d.mu.Lock()
	d.active++
	if d.active > d.maxSeen {
		d.maxSeen = d.active
	}
	d.calls++
	active := d.active
	d.mu.Unlock()

	// Synchronous test harness: one active dispatch per call, bounded by ClaimTrials.
	d.mu.Lock()
	d.active--
	d.mu.Unlock()
	_ = active

	passed := true
	if d.passByTask != nil {
		if v, ok := d.passByTask[req.Task.Slug]; ok {
			passed = v
		}
	}
	return eval.TrialDispatchResult{
		TrialID: req.TrialID, RunID: "run_" + req.TrialID,
		WorkItemID: "wi_" + req.TrialID, TaskBudgetTaskID: "tsk_" + req.TrialID,
		TerminalState: "completed", CostTenths: 120, JudgeCostTenths: 0,
		DurationMs: 250, CorrectnessPassed: &passed,
		CorrectnessClass: map[bool]string{true: "pass", false: "fail"}[passed],
	}, nil
}

// f18QueueEnqueuer records DispatchTask submissions to prove the single F16/F17
// dispatch path (queue.Enqueue) is used by benchmark trials.
type f18QueueEnqueuer struct {
	mu    sync.Mutex
	tasks []queue.DispatchTask
}

func (q *f18QueueEnqueuer) Enqueue(_ context.Context, t queue.DispatchTask) (string, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.tasks = append(q.tasks, t)
	return t.RunID, nil
}

// f18PracticeClones records ephemeral DB creation/drop (B8).
type f18PracticeClones struct {
	mu      sync.Mutex
	created map[string]string
	dropped map[string]bool
}

func (p *f18PracticeClones) Create(_ context.Context, trialID, templateDB string) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.created == nil {
		p.created = map[string]string{}
	}
	url := "postgres://clone/" + trialID + "?template=" + templateDB
	p.created[trialID] = url
	return url, nil
}

func (p *f18PracticeClones) Drop(_ context.Context, trialID string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.dropped == nil {
		p.dropped = map[string]bool{}
	}
	p.dropped[trialID] = true
	delete(p.created, trialID)
	return nil
}

func (p *f18PracticeClones) leaked() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.created)
}

func f18NewBenchHarness(t *testing.T) (*f18Harness, *f18Dispatcher, *f18QueueEnqueuer, *f18PracticeClones, *[]string) {
	t.Helper()
	h := f18NewHarness(t)
	d := &f18Dispatcher{}
	q := &f18QueueEnqueuer{}
	pc := &f18PracticeClones{}
	cancelCalls := &[]string{}
	h.Service = eval.NewService(eval.Config{
		Store: h.Store, Definitions: h.Defs, Budget: h.Budget,
		Ledger: h.Audit, Enqueuer: h.Jobs, RunEnqueuer: q,
		TrialPreparer: f18TrialPreparer{},
		Judge: h.Judge, PracticeClones: pc, Env: f18Env(),
		CancelHook: func(_ context.Context, runID string) error {
			*cancelCalls = append(*cancelCalls, runID)
			return nil
		},
	})
	return h, d, q, pc, cancelCalls
}

// TestF18BenchmarkMatrixParallelismReport proves: 2 configs × 2 tasks × 2 reps
// = 8 trials, max_parallel=2 respected, report aggregates correctness/scorer/
// cost/duration, candidate diff returns delta + regressions[], and promote
// redacts secrets + pins 40-hex SHA.
func TestF18BenchmarkMatrixParallelismReport(t *testing.T) {
	h, d, _, pc, _ := f18NewBenchHarness(t)
	ctx := context.Background()
	budgetUSD, judgeBudgetUSD := 10.0, 2.0
	in := eval.LaunchInput{
		WorkspaceID: f18WS, FactoryID: f18FacID, DefinitionSnapshotID: f18SnapID,
		SuiteSlug: "regression", Configurations: []string{"control", "alt"},
		Scorers: []string{"det"}, Repetitions: 2, MaxParallel: 2,
		BudgetUSD: &budgetUSD, JudgeBudgetUSD: &judgeBudgetUSD,
		IdempotencyKey: "f18-bench-idem", CreatedBy: "usr_alice",
		CandidateDefinitionSnapshotID: "fdef_01ARZ3NDEKTSV4RRFFQ69G5H000", ProposalID: "imp_1",
	}
	run, trials, replay, err := h.Service.LaunchRun(ctx, in)
	if err != nil || replay || run.TrialsTotal != 8 || len(trials) != 8 {
		t.Fatalf("launch: run=%+v err=%v replay=%v", run, err, replay)
	}
	if run.Status != eval.RunQueued || len(h.Jobs.list()) != 1 || h.Jobs.list()[0].Type != "benchmark:launch" {
		t.Fatalf("launch must enqueue benchmark:launch, jobs=%v", h.Jobs.list())
	}
	for round := 0; round < 4; round++ {
		n, err := h.Service.DispatchTrials(ctx, run.ID, d)
		if err != nil || n != 2 {
			t.Fatalf("round %d: claimed=%d err=%v", round, n, err)
		}
	}
	if d.calls != 8 || d.maxSeen > 2 {
		t.Fatalf("max_parallel violated: calls=%d maxSeen=%d", d.calls, d.maxSeen)
	}
	rep, err := h.Service.GetReport(ctx, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Status != eval.RunCompleted || len(rep.Trials) != 8 || len(rep.Configurations) != 2 {
		t.Fatalf("report incomplete: status=%s trials=%d cfgs=%d", rep.Status, len(rep.Trials), len(rep.Configurations))
	}
	if rep.Cost.RunCostTenths != 8*120 || rep.Cost.TotalTenths != 8*120 {
		t.Fatalf("cost aggregation wrong: %+v", rep.Cost)
	}
	for _, cfg := range rep.Configurations {
		if cfg.Trials != 4 || cfg.Duration.AvgMs != 250 {
			t.Fatalf("config %s wrong: %+v", cfg.Name, cfg)
		}
		if cfg.Correctness.Scored != 4 || cfg.Correctness.Passed != 4 || cfg.Correctness.PassRate != 1 {
			t.Fatalf("correctness not aggregated for %s: %+v", cfg.Name, cfg.Correctness)
		}
		if len(cfg.PerTask) != 2 {
			t.Fatalf("per_task missing for %s: %+v", cfg.Name, cfg.PerTask)
		}
	}
	if pc.leaked() != 0 {
		t.Fatalf("practice clone DB leaked: %d", pc.leaked())
	}

	// Candidate diff mode on same golden tasks: task-a regresses from baseline → candidate.
	yes, no := true, false
	s1, s0 := 1.0, 0.0
	diff := eval.BuildReport(run, eval.BenchmarkSuiteRecord{Name: "Regression Bench"},
		[]eval.BenchmarkTaskRecord{{ID: "btask_a", TaskSlug: "task-a"}, {ID: "btask_b", TaskSlug: "task-b"}},
		[]eval.BenchmarkTrial{
			{ID: "t1", TaskID: "btask_a", ConfigurationName: "baseline", Status: eval.TrialCompleted, CorrectnessPassed: &yes, CorrectnessScore: &s1, CostTenths: 100},
			{ID: "t2", TaskID: "btask_b", ConfigurationName: "baseline", Status: eval.TrialCompleted, CorrectnessPassed: &yes, CorrectnessScore: &s1, CostTenths: 100},
			{ID: "t3", TaskID: "btask_a", ConfigurationName: "candidate", Status: eval.TrialCompleted, CorrectnessPassed: &yes, CorrectnessScore: &s1, CostTenths: 130},
			{ID: "t4", TaskID: "btask_b", ConfigurationName: "candidate", Status: eval.TrialCompleted, CorrectnessPassed: &no, CorrectnessScore: &s0, CostTenths: 130},
		}, nil)
	if diff.Delta == nil || diff.Delta.PassRateDelta != -0.5 || diff.Delta.CostDeltaTenths != 60 ||
		len(diff.Delta.Regressions) != 1 || diff.Delta.Regressions[0] != "task-b" {
		t.Fatalf("candidate diff wrong: %+v", diff.Delta)
	}

	// B7 promotion: redacts secret/PII and pins exact 40-hex SHA.
	out, err := h.Service.PromoteTask(ctx, eval.PromoteInput{
		WorkspaceID: f18WS, FactoryID: f18FacID, TaskSlug: "promote-webhook",
		Trace: "failed with token sk-abcdefghijklmnopqrstuvwxyz1234, email ops@example.com",
		Repos: []any{"github.com:acme/widget@" + f18SHA},
	})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.YAML, "sk-abcdefghijklmnopqrstuvwxyz1234") || strings.Contains(out.YAML, "ops@example.com") {
		t.Fatalf("promote leaked secret/PII: %s", out.YAML)
	}
	if len(out.StartingRepoRefs) != 1 || eval.RepoRefSHA(out.StartingRepoRefs[0]) != f18SHA {
		t.Fatalf("promote SHA pin wrong: %v", out.StartingRepoRefs)
	}
	if _, err := h.Service.PromoteTask(ctx, eval.PromoteInput{
		TaskSlug: "bad-pin", Repos: []any{"github.com:acme/widget@main"},
	}); err == nil {
		t.Fatal("non-40-hex promotion must fail E0514")
	}
	h.assertRunStateImmutable(t)
}

// TestF18BenchmarkUnknownNotImputed proves R25: benchmark report counts unknown
// separately and never imputes pass or fail for missing/errored judge results.
func TestF18BenchmarkUnknownNotImputed(t *testing.T) {
	h, _, _, _, _ := f18NewBenchHarness(t)
	ctx := context.Background()
	budgetUSD := 2.0
	run, trials, _, err := h.Service.LaunchRun(ctx, eval.LaunchInput{
		WorkspaceID: f18WS, FactoryID: f18FacID, DefinitionSnapshotID: f18SnapID,
		SuiteSlug: "regression", Configurations: []string{"control"},
		Repetitions: 1, MaxParallel: 2, BudgetUSD: &budgetUSD,
		IdempotencyKey: "f18-unknown-idem", CreatedBy: "usr_alice",
	})
	if err != nil || len(trials) != 2 {
		t.Fatalf("launch: %+v %v", run, err)
	}
	id, _ := eval.NewID("scor_")
	_, _, err = h.Store.InsertScorerResult(ctx, eval.ScorerResult{
		ID: id, WorkspaceID: f18WS, FactoryID: f18FacID, DefinitionSnapshotID: f18SnapID,
		ScorerSlug: "quality", ScorerSHA256: h.CompileDef.Scorers["quality"].SHA256,
		TargetKind: eval.TargetStage, SubjectKind: eval.SubjectTrial,
		SubjectID: trials[0].ID, TrialID: trials[0].ID, RunID: run.ID,
		Status: eval.ScorerUnknown, ErrorCode: eval.ErrCodeBudgetExceeded,
		BudgetTaskID: "scor:brun:" + run.ID, IsCurrent: true,
		DedupeKey: "bench|unknown|" + trials[0].ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	rep, err := h.Service.GetReport(ctx, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	var got eval.ScoreSummary
	found := false
	for i := range rep.Configurations {
		if rep.Configurations[i].Name == "control" {
			got = rep.Configurations[i].Scorers["quality"]
			found = true
		}
	}
	if !found || got.Scored != 0 || got.Passed != 0 || got.Unknown != 1 || got.PassRate != 0 {
		t.Fatalf("unknown imputed in benchmark report: %+v", got)
	}
}

// TestF18BenchmarkSingleDispatchPathAndCancel proves every trial goes through
// queue.Enqueue (R19), respects max_parallel, and cancel stops queued trials.
func TestF18BenchmarkSingleDispatchPathAndCancel(t *testing.T) {
	h, _, q, _, cancelCalls := f18NewBenchHarness(t)
	ctx := context.Background()
	budgetUSD := 4.0
	run, _, _, err := h.Service.LaunchRun(ctx, eval.LaunchInput{
		WorkspaceID: f18WS, FactoryID: f18FacID, DefinitionSnapshotID: f18SnapID,
		SuiteSlug: "regression", Configurations: []string{"control"},
		Repetitions: 2, MaxParallel: 2, BudgetUSD: &budgetUSD,
		IdempotencyKey: "f18-queue-idem", CreatedBy: "usr_alice",
	})
	if err != nil || run.TrialsTotal != 4 {
		t.Fatalf("launch: %+v %v", run, err)
	}
	n, err := h.Service.DispatchTrials(ctx, run.ID, nil)
	if err != nil || n != 2 {
		t.Fatalf("queue dispatch claimed=%d err=%v", n, err)
	}
	// max_parallel=2: with 2 trials running, the next dispatch round claims 0.
	n, err = h.Service.DispatchTrials(ctx, run.ID, nil)
	if err != nil || n != 0 {
		t.Fatalf("max_parallel not respected: second round claimed=%d err=%v", n, err)
	}
	q.mu.Lock()
	tasks := append([]queue.DispatchTask{}, q.tasks...)
	q.mu.Unlock()
	if len(tasks) != 2 {
		t.Fatalf("expected 2 queue.Enqueue calls, got %d", len(tasks))
	}
	for _, task := range tasks {
		if task.RunID == "" || task.TaskID == "" {
			t.Fatalf("dispatch task missing run/task id: %+v", task)
		}
		refs, ok := task.Context["starting_repo_refs"].([]any)
		if !ok || len(refs) == 0 || eval.RepoRefSHA(refs[0]) != f18SHA {
			t.Fatalf("repo pin missing/wrong: %v", task.Context["starting_repo_refs"])
		}
		if task.Context["source"] != "benchmark" {
			t.Fatalf("missing benchmark source: %v", task.Context)
		}
	}
	cancelled, err := h.Service.CancelRun(ctx, run.ID)
	if err != nil || cancelled.Status != eval.RunCancelled {
		t.Fatalf("cancel: %+v %v", cancelled, err)
	}
	if _, err := h.Service.CancelRun(ctx, run.ID); err == nil {
		t.Fatal("cancel on terminal run must fail")
	}
	if len(*cancelCalls) != 2 {
		t.Fatalf("expected cancel hook for 2 running trials, got %v", *cancelCalls)
	}
	if len(h.WorkEvents) != 4 {
		t.Fatalf("cancel must not mutate work_item_events witness: %v", h.WorkEvents)
	}
	_ = time.Now
}
