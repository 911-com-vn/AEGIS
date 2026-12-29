package eval

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/aegis/aegis/internal/budget"
	"github.com/aegis/aegis/internal/factory/definition"
)

const f18SnapID = "fdef_01ARZ3NDEKTSV4RRFFQ69G5FAV"

type benchDispatcher struct {
	mu       sync.Mutex
	active   int
	maxSeen  int
	calls    int
	clones   map[string]string
	passedBy map[string]bool
}

func (d *benchDispatcher) DispatchTrial(_ context.Context, req TrialDispatchRequest) (TrialDispatchResult, error) {
	d.mu.Lock()
	d.active++
	if d.active > d.maxSeen {
		d.maxSeen = d.active
	}
	d.calls++
	d.mu.Unlock()
	// Synchronous test dispatcher: active count is bounded by ClaimTrials slots.
	d.mu.Lock()
	d.active--
	d.mu.Unlock()
	passed := true
	if d.passedBy != nil {
		if v, ok := d.passedBy[req.Task.Slug]; ok {
			passed = v
		}
	}
	cloneURL := ""
	if d.clones != nil {
		cloneURL = d.clones[req.TrialID]
	}
	_ = cloneURL
	return TrialDispatchResult{
		TrialID: req.TrialID, RunID: "run_" + req.TrialID,
		WorkItemID: "wi_" + req.TrialID, TaskBudgetTaskID: "tsk_" + req.TrialID,
		TerminalState: "completed", CostTenths: 100, DurationMs: 500,
		CorrectnessPassed: &passed, CorrectnessClass: map[bool]string{true: "pass", false: "fail"}[passed],
	}, nil
}

type fakePracticeClone struct {
	mu      sync.Mutex
	created map[string]string
	dropped map[string]bool
}

func (f *fakePracticeClone) Create(_ context.Context, trialID, templateDB string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.created == nil {
		f.created = map[string]string{}
	}
	url := "postgres://clone/" + trialID
	f.created[trialID] = url
	return url, nil
}

func (f *fakePracticeClone) Drop(_ context.Context, trialID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.dropped == nil {
		f.dropped = map[string]bool{}
	}
	f.dropped[trialID] = true
	delete(f.created, trialID)
	return nil
}

func TestBenchmarkLaunchDispatchReportAndCancel(t *testing.T) {
	files := fixtureFiles(t, "valid")
	store := NewMemoryStore()
	tb := budget.NewInMemoryTaskBudget()
	svc := NewService(Config{
		Store: store, Definitions: staticDefs{f18SnapID: definition.Snapshot{Files: files}},
		Budget: tb, Env: validEnv(),
		Judge:          &fakeJudge{out: JudgeOutput{RawContent: `{"classification":"clean","reasoning":"ok"}`, InputTokens: 1000, OutputTokens: 100}},
		PracticeClones: &fakePracticeClone{},
	})
	ctx := context.Background()
	budgetUSD := 10.0
	reps := 2
	in := LaunchInput{
		WorkspaceID: "ws_f18", FactoryID: "fac_01ARZ3NDEKTSV4RRFFQ69G5FAV",
		DefinitionSnapshotID: f18SnapID, SuiteSlug: "regression",
		Configurations: []string{"control", "alt"},
		Scorers:        []string{"det"}, Repetitions: reps, MaxParallel: 2,
		BudgetUSD: &budgetUSD, IdempotencyKey: "idem-1", CreatedBy: "usr_test",
	}
	run, trials, replay, err := svc.LaunchRun(ctx, in)
	if err != nil || replay || run.TrialsTotal != 8 || len(trials) != 8 {
		t.Fatalf("launch: run=%+v trials=%d replay=%v err=%v", run, len(trials), replay, err)
	}
	// Idempotent replay.
	_, _, replay, err = svc.LaunchRun(ctx, in)
	if err != nil || !replay {
		t.Fatalf("expected idempotent replay, got replay=%v err=%v", replay, err)
	}
	d := &benchDispatcher{clones: map[string]string{}}
	// Dispatch in rounds: maxParallel=2 active at a time.
	for round := 0; round < 4; round++ {
		n, err := svc.DispatchTrials(ctx, run.ID, d)
		if err != nil {
			t.Fatalf("round %d: %v", round, err)
		}
		if n != 2 {
			all, _, _ := store.ListTrials(ctx, run.ID, "", 200)
			t.Fatalf("round %d expected 2 claimed trials, got %d; states=%v", round, n, trialStates(all))
		}
	}
	if d.calls != 8 || d.maxSeen > 2 {
		t.Fatalf("parallelism violated: calls=%d maxSeen=%d", d.calls, d.maxSeen)
	}
	rep, err := svc.GetReport(ctx, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Status != RunCompleted || len(rep.Configurations) != 2 || len(rep.Trials) != 8 || rep.Cost.TotalTenths != 800 {
		t.Fatalf("unexpected report status=%s cfgs=%d trials=%d cost=%d", rep.Status, len(rep.Configurations), len(rep.Trials), rep.Cost.TotalTenths)
	}
	for _, cfg := range rep.Configurations {
		if cfg.Correctness.Scored != 4 || cfg.Correctness.Passed != 4 {
			t.Fatalf("correctness not aggregated for %s: %+v", cfg.Name, cfg.Correctness)
		}
	}
	// Practice clone must always be dropped after trial terminal.
	pc := svc.cfg.PracticeClones.(*fakePracticeClone)
	pc.mu.Lock()
	remaining := len(pc.created)
	pc.mu.Unlock()
	if remaining != 0 {
		t.Fatalf("practice clones leaked: %d", remaining)
	}

	// Cancel a fresh run.
	in2 := in
	in2.IdempotencyKey = "idem-2"
	run2, _, _, err := svc.LaunchRun(ctx, in2)
	if err != nil {
		t.Fatal(err)
	}
	cancelled, err := svc.CancelRun(ctx, run2.ID)
	if err != nil || cancelled.Status != RunCancelled {
		t.Fatalf("cancel: %+v %v", cancelled, err)
	}
	if _, err := svc.CancelRun(ctx, run2.ID); err == nil {
		t.Fatal("second cancel should return benchmark_not_cancellable")
	}
}

func TestCandidateDiffMode(t *testing.T) {
	files := fixtureFiles(t, "valid")
	store := NewMemoryStore()
	svc := NewService(Config{
		Store: store, Definitions: staticDefs{f18SnapID: definition.Snapshot{Files: files}},
		Budget: budget.NewInMemoryTaskBudget(), Env: validEnv(),
	})
	ctx := context.Background()
	budgetUSD := 5.0
	run, _, _, err := svc.LaunchRun(ctx, LaunchInput{
		WorkspaceID: "ws_f18", FactoryID: "fac_01ARZ3NDEKTSV4RRFFQ69G5FAV",
		DefinitionSnapshotID: f18SnapID, SuiteSlug: "regression",
		Configurations: []string{"control"}, Repetitions: 1, BudgetUSD: &budgetUSD,
		CandidateDefinitionSnapshotID: "fdef_01ARZ3NDEKTSV4RRFFQ69G5FAV", ProposalID: "imp_1",
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = run
	yes, no := true, false
	// First task passes baseline and candidate; second regresses in candidate.
	rep := BuildReport(run, BenchmarkSuiteRecord{Name: "Bench"},
		[]BenchmarkTaskRecord{{ID: "btask_a", TaskSlug: "task-a"}, {ID: "btask_b", TaskSlug: "task-b"}},
		[]BenchmarkTrial{
			{ID: "t1", TaskID: "btask_a", ConfigurationName: "baseline", Status: TrialCompleted, CorrectnessPassed: &yes},
			{ID: "t2", TaskID: "btask_b", ConfigurationName: "baseline", Status: TrialCompleted, CorrectnessPassed: &yes},
			{ID: "t3", TaskID: "btask_a", ConfigurationName: "candidate", Status: TrialCompleted, CorrectnessPassed: &yes},
			{ID: "t4", TaskID: "btask_b", ConfigurationName: "candidate", Status: TrialCompleted, CorrectnessPassed: &no},
		}, nil)
	if rep.Delta == nil || len(rep.Delta.Regressions) != 1 || rep.Delta.Regressions[0] != "task-b" {
		t.Fatalf("candidate diff wrong: %+v", rep.Delta)
	}
}

func TestPromoteTaskRedactsAndPinsSHA(t *testing.T) {
	svc := NewService(Config{Store: NewMemoryStore(), Env: validEnv()})
	ctx := context.Background()
	out, err := svc.PromoteTask(ctx, PromoteInput{
		WorkspaceID: "ws_f18", FactoryID: "fac_1", TaskSlug: "fix-secret-leak",
		Trace:          "failed with sk-abcdefghijklmnopqrstuvwxyz1234 and user@example.com",
		CommitSHA:      "0123456789abcdef0123456789abcdef01234567",
		Repos:          []any{"github.com:acme/widget@0123456789abcdef0123456789abcdef01234567"},
		ScorerResultID: "scor_01ARZ3NDEKTSV4RRFFQ69G5FAV",
	})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.YAML, "sk-abcdefghijklmnopqrstuvwxyz1234") || strings.Contains(out.YAML, "user@example.com") {
		t.Fatalf("promote leaked secret/PII: %s", out.YAML)
	}
	if out.Redactions < 2 || len(out.StartingRepoRefs) != 1 || RepoRefSHA(out.StartingRepoRefs[0]) != "0123456789abcdef0123456789abcdef01234567" {
		t.Fatalf("promote output wrong: %+v", out)
	}
	if _, err := svc.PromoteTask(ctx, PromoteInput{TaskSlug: "bad-sha", CommitSHA: "main"}); err == nil {
		t.Fatal("non-40-hex SHA must be rejected")
	}
}

func trialStates(trials []BenchmarkTrial) []string {
	out := make([]string, 0, len(trials))
	for _, t := range trials {
		out = append(out, t.Status)
	}
	return out
}

func TestIDPrefixAndBudgetTaskID(t *testing.T) {
	for _, prefix := range []string{"scor", "bench", "btask", "brun", "trial"} {
		id, err := NewID(prefix + "_")
		if err != nil || !IsValidPrefixedID(id, prefix) {
			t.Fatalf("invalid ID %q err=%v", id, err)
		}
	}
	if got := BudgetTaskID("wi_1", "run_1", ""); got != "scor:wi_1" {
		t.Fatalf("budget id=%q", got)
	}
	if got := BudgetTaskID("wi_1", "run_1", "brun_1"); got != "scor:brun:brun_1" {
		t.Fatalf("benchmark budget id=%q", got)
	}
}
