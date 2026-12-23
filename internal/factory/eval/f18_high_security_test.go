package eval

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/budget"
	"github.com/aegis/aegis/internal/factory/definition"
	"github.com/aegis/aegis/internal/factory/workitem"
	"github.com/aegis/aegis/internal/queue"
)

type f18HighReconcilingClone struct {
	fakePracticeClone
	url       string
	createErr error
	droppedN  int
}

func (f *f18HighReconcilingClone) Create(ctx context.Context, trialID, templateDB string) (string, error) {
	if f.createErr != nil {
		return "", f.createErr
	}
	if f.url != "" {
		return f.url, nil
	}
	return f.fakePracticeClone.Create(ctx, trialID, templateDB)
}

func (f *f18HighReconcilingClone) Reconcile(_ context.Context, _ time.Duration) (int, error) {
	return f.droppedN, nil
}

type f18HighDummyEnqueuer struct {
	calls int
}

func (e *f18HighDummyEnqueuer) Enqueue(_ context.Context, _ queue.DispatchTask) (string, error) {
	e.calls++
	return "job_1", nil
}

type f18HighPreparer struct {
	err   error
	calls int
}

func (p *f18HighPreparer) Prepare(_ context.Context, req workitem.StageRequest) (workitem.PreparedInvocation, error) {
	p.calls++
	if p.err != nil {
		return workitem.PreparedInvocation{}, p.err
	}
	return workitem.PreparedInvocation{
		Engine: "claude", Model: "claude-haiku-4-5", Profile: "readonly",
		Isolation: "gvisor", EgressBroker: true, WorkerInvocationID: "winv_1",
	}, nil
}

type f18HighRunResolver struct {
	rc  RunContext
	err error
}

func (r f18HighRunResolver) ResolveRun(_ context.Context, _ string) (RunContext, error) {
	return r.rc, r.err
}

func TestF18HighF1PracticeCloneAllowlistAndSanitize(t *testing.T) {
	if IsPracticeTemplateAllowed("aegis_bench_tpl", nil) {
		t.Fatal("empty allowlist must disable practice clones by default")
	}
	env := []string{"AEGIS_PRACTICE_TEMPLATE_ALLOWLIST=aegis_bench_tpl,other_tpl"}
	if !IsPracticeTemplateAllowed("aegis_bench_tpl", env) {
		t.Fatal("allowlisted template must be allowed")
	}
	for _, bad := range []string{"postgres", "aegis", "aegis_test", "tpl; DROP TABLE x", "not_listed"} {
		if IsPracticeTemplateAllowed(bad, env) {
			t.Fatalf("template %q must be rejected", bad)
		}
	}
	gwEnv := []string{"AEGIS_PG_DSN=postgres://gw:secret@10.0.0.1:5432/aegis?sslmode=disable"}
	if err := sanitizePracticeDBURL("postgres://gw:secret@10.0.0.1:5432/aegis_trial_1?sslmode=disable", gwEnv); err == nil {
		t.Fatal("reusing gateway credentials must be rejected")
	}
	if err := sanitizePracticeDBURL("postgres://trial_u:tp@10.0.0.2:5432/aegis_trial_1?sslmode=disable", gwEnv); err != nil {
		t.Fatalf("isolated practice URL rejected: %v", err)
	}
	if !IsPracticeCloneDBName("aegis_trial_01ARZ3") || IsPracticeCloneDBName("aegis_prod") {
		t.Fatal("IsPracticeCloneDBName mismatch")
	}

	// Reconciler is invoked via ReconcilePracticeClones.
	pc := &f18HighReconcilingClone{droppedN: 3}
	svc := NewService(Config{PracticeClones: pc, Env: env})
	n, err := svc.ReconcilePracticeClones(context.Background(), time.Hour)
	if err != nil || n != 3 {
		t.Fatalf("reconcile got n=%d err=%v, want 3 nil", n, err)
	}
}

func TestF18HighF1PracticeCloneFailClosedInDispatch(t *testing.T) {
	files := fixtureFiles(t, "valid")
	// Enable practiceClone in factory.yaml.
	for i := range files {
		if files[i].Path == "factory.yaml" {
			files[i].Content = strings.Replace(files[i].Content, "enabled: false", "enabled: true", 1)
		}
	}
	store := NewMemoryStore()
	pc := &f18HighReconcilingClone{createErr: errors.New("clone boom")}
	enq := &f18HighDummyEnqueuer{}
	// Allowlist empty -> fail closed with practice_clone_disallowed, 0 dispatch.
	svc := NewService(Config{
		Store: store, Definitions: staticDefs{f18SnapID: definition.Snapshot{Files: files}},
		PracticeClones: pc, RunEnqueuer: enq, Env: validEnv(),
	})
	budgetUSD := 5.0
	run, _, _, err := svc.LaunchRun(context.Background(), LaunchInput{
		WorkspaceID: "ws_f18", FactoryID: "fac_01", DefinitionSnapshotID: f18SnapID,
		SuiteSlug: "regression", Configurations: []string{"control"},
		Repetitions: 1, MaxParallel: 2, BudgetUSD: &budgetUSD, IdempotencyKey: "f18-f1-1",
	})
	if err != nil {
		t.Fatalf("launch: %v", err)
	}
	if _, err := svc.DispatchTrials(context.Background(), run.ID, nil); err != nil {
		t.Fatalf("dispatch: %v", err)
	}
	if enq.calls != 0 {
		t.Fatalf("expected 0 dispatches when practice clone disallowed, got %d", enq.calls)
	}
	trials, _, _ := store.ListTrials(context.Background(), run.ID, "", 10)
	if len(trials) == 0 || trials[0].Status != TrialFailed || trials[0].ErrorCode != "practice_clone_disallowed" {
		t.Fatalf("expected practice_clone_disallowed, got %+v", trials)
	}
}

func TestF18HighF2BranchOverrideAndFloor(t *testing.T) {
	if err := checkBranchOverrideConflict(BenchConfig{
		Name: "bad", Branch: "feat/x", Workers: []definition.BenchmarkWorkerOverride{{Worker: "impl"}},
	}); err == nil || !strings.Contains(err.Error(), definition.ErrBenchmarkBranchOverride) {
		t.Fatalf("expected E0531 error, got %v", err)
	}
	files := fixtureFiles(t, "valid")
	store := NewMemoryStore()
	enq := &f18HighDummyEnqueuer{}
	// Without TrialPreparer, configuration with worker overrides must NOT enqueue DispatchTask directly.
	svc := NewService(Config{
		Store: store, Definitions: staticDefs{f18SnapID: definition.Snapshot{Files: files}},
		RunEnqueuer: enq, Env: validEnv(),
	})
	budgetUSD := 5.0
	run, _, _, err := svc.LaunchRun(context.Background(), LaunchInput{
		WorkspaceID: "ws_f18", FactoryID: "fac_01", DefinitionSnapshotID: f18SnapID,
		SuiteSlug: "regression", Configurations: []string{"control"},
		Repetitions: 1, MaxParallel: 2, BudgetUSD: &budgetUSD, IdempotencyKey: "f18-f2-1",
	})
	if err != nil {
		t.Fatalf("launch: %v", err)
	}
	if _, err := svc.DispatchTrials(context.Background(), run.ID, nil); err != nil {
		t.Fatalf("dispatch: %v", err)
	}
	if enq.calls != 0 {
		t.Fatalf("expected 0 direct enqueues without TrialPreparer, got %d", enq.calls)
	}
	trials, _, _ := store.ListTrials(context.Background(), run.ID, "", 10)
	if trials[0].Status != TrialFailed || trials[0].ErrorCode != "benchmark_override_requires_prepare" {
		t.Fatalf("expected benchmark_override_requires_prepare, got %+v", trials[0])
	}

	// With TrialPreparer denying floor -> fail closed, 0 dispatch.
	store2 := NewMemoryStore()
	prep := &f18HighPreparer{err: errors.New("floor violation")}
	svc2 := NewService(Config{
		Store: store2, Definitions: staticDefs{f18SnapID: definition.Snapshot{Files: files}},
		RunEnqueuer: enq, TrialPreparer: prep, Env: validEnv(),
	})
	run2, _, _, err := svc2.LaunchRun(context.Background(), LaunchInput{
		WorkspaceID: "ws_f18", FactoryID: "fac_01", DefinitionSnapshotID: f18SnapID,
		SuiteSlug: "regression", Configurations: []string{"control"},
		Repetitions: 1, MaxParallel: 2, BudgetUSD: &budgetUSD, IdempotencyKey: "f18-f2-2",
	})
	if err != nil {
		t.Fatalf("launch2: %v", err)
	}
	if _, err := svc2.DispatchTrials(context.Background(), run2.ID, nil); err != nil {
		t.Fatalf("dispatch2: %v", err)
	}
	if prep.calls == 0 || enq.calls != 0 {
		t.Fatalf("expected preparer called (%d) and 0 enqueues (%d)", prep.calls, enq.calls)
	}
}

func TestF18HighF3ManualResultBindsRunContext(t *testing.T) {
	files := fixtureFiles(t, "valid")
	store := NewMemoryStore()
	svc := NewService(Config{
		Store: store, Definitions: staticDefs{f18SnapID: definition.Snapshot{Files: files}},
		Env: validEnv(),
		RunContextResolver: f18HighRunResolver{rc: RunContext{
			RunID: "run_other", WorkspaceID: "ws_B", FactoryID: "fac_B", State: "completed", OutputText: "secret-B",
		}},
	})
	_, err := svc.ManualResult(context.Background(), ManualInput{
		WorkspaceID: "ws_A", FactoryID: "fac_A", DefinitionSnapshotID: f18SnapID,
		ScorerSlug: "quality", RunID: "run_other", State: "completed",
	})
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-factory manual result got %v, want ErrNotFound", err)
	}
}

func TestF18HighF4JudgeRoutePolicyAndSovereign(t *testing.T) {
	if err := ValidateJudgeRouteURL("http://api.anthropic.com/v1/messages", nil); err == nil {
		t.Fatal("non-HTTPS judge URL must be rejected")
	}
	if err := ValidateJudgeRouteURL("http://127.0.0.1:8080/v1", nil); err == nil {
		t.Fatal("loopback without dev flag must be rejected")
	}
	if err := ValidateJudgeRouteURL("http://127.0.0.1:8080/v1", []string{"AEGIS_EVAL_ALLOW_LOOPBACK_JUDGE=true"}); err != nil {
		t.Fatalf("loopback with dev flag should pass: %v", err)
	}
	if err := ValidateJudgeRouteURL("https://user:pass@judge.example/v1", nil); err == nil {
		t.Fatal("userinfo in URL must be rejected")
	}
	if err := ValidateJudgeRouteURL("https://169.254.169.254/latest/meta-data", nil); err == nil {
		t.Fatal("metadata IP must be rejected")
	}
	if err := ValidateJudgeRouteURL("https://evil.example/v1", []string{"AEGIS_EVAL_JUDGE_HOST_ALLOWLIST=judge.example,*.internal.local"}); err == nil {
		t.Fatal("host outside allowlist must be rejected")
	}
	if err := ValidateJudgeAPIKeyEnv("PATH", nil); err == nil {
		t.Fatal("PATH must be rejected as api_key_env")
	}
	if err := ValidateJudgeAPIKeyEnv("AEGIS_PG_DSN", nil); err == nil {
		t.Fatal("AEGIS_PG_DSN must be rejected as api_key_env")
	}
	if err := ValidateJudgeAPIKeyEnv("ANTHROPIC_API_KEY", nil); err != nil {
		t.Fatalf("ANTHROPIC_API_KEY should be allowed: %v", err)
	}

	// Sovereign workspace rejects cloud route and accepts local route.
	sc := &CompiledScorer{Slug: "q", Judge: &JudgeDecl{Provider: "anthropic", Model: "m", Route: "cloud-r"}}
	def := &CompiledDefinition{FactoryXAegis: map[string]any{"dataResidency": "sovereign"}}
	sovEnv := []string{
		`AEGIS_EVAL_JUDGE_ROUTES={"cloud-r":{"provider":"anthropic","base_url":"https://judge.example/v1","api_key_env":"AEGIS_TEST_JUDGE_KEY","model":"m","residency":"cloud"},"local-r":{"provider":"anthropic","base_url":"https://local.judge.internal/v1","api_key_env":"AEGIS_TEST_JUDGE_KEY","model":"m","residency":"local"}}`,
	}
	if _, ok, code := ResolveJudge(sc, def, sovEnv); ok || code != ErrCodeJudgeRouteUnavailable {
		t.Fatalf("sovereign cloud route got ok=%v code=%s, want false %s", ok, code, ErrCodeJudgeRouteUnavailable)
	}
	sc.Judge.Route = "local-r"
	if _, ok, code := ResolveJudge(sc, def, sovEnv); !ok {
		t.Fatalf("sovereign local route rejected: %s", code)
	}

	// HTTPJudgeCaller must block redirects.
	t.Setenv("AEGIS_EVAL_ALLOW_LOOPBACK_JUDGE", "true")
	t.Setenv("AEGIS_TEST_JUDGE_KEY", "dummy-key")
	redirected := false
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		redirected = true
		w.WriteHeader(http.StatusOK)
	}))
	defer target.Close()
	src := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusFound)
	}))
	defer src.Close()
	caller := &HTTPJudgeCaller{Client: src.Client()}
	_, _ = caller.Call(context.Background(), JudgeSpec{
		JudgeDecl: JudgeDecl{Model: "m"}, BaseURL: src.URL, APIKeyEnv: "AEGIS_TEST_JUDGE_KEY",
	}, JudgePrompt{System: "s", User: "u"})
	if redirected {
		t.Fatal("HTTPJudgeCaller followed redirect")
	}
}

func TestF18HighF5BudgetFirstWriterWinsAndNoSucceededOnExceeded(t *testing.T) {
	tb := budget.NewInMemoryTaskBudget()
	tb.SetLimit("scor:wi_1", 100)
	tb.SetLimit("scor:wi_1", 9999)
	if got := tb.Limit("scor:wi_1"); got != 100 {
		t.Fatalf("SetLimit must be first-writer-wins: got %d, want 100", got)
	}

	// Reserve exceeds budget -> Judge.Call NOT called, status unknown, budget_error=exceeded.
	files := fixtureFiles(t, "valid")
	store := NewMemoryStore()
	tb2 := budget.NewInMemoryTaskBudget()
	tb2.SetLimit("scor:wi_low", 5) // below BudgetSafetyTenths (10)
	judgeCalls := 0
	judge := &fakeJudge{out: JudgeOutput{RawContent: `{"classification":"clean","reasoning":"ok"}`, InputTokens: 100, OutputTokens: 50}, calls: &judgeCalls}
	svc := NewService(Config{
		Store: store, Definitions: staticDefs{f18SnapID: definition.Snapshot{Files: files}},
		Budget: tb2, Judge: judge, Env: validEnv(),
	})
	_ = svc.OnRunTerminal(context.Background(), RunTerminalEvent{
		WorkspaceID: "ws_f18", FactoryID: "fac_01", DefinitionSnapshotID: f18SnapID,
		WorkItemID: "wi_low", StageRunID: "sr_1", RunID: "run_1",
		Stage: "implement", WorkerSlug: "impl", State: "completed", OutputText: "ok",
	})
	rows, _ := store.ListScorerResults(context.Background(), ScorerResultFilter{FactoryID: "fac_01", Limit: 10})
	if len(rows) != 1 {
		t.Fatalf("expected 1 queued scorer result, got %d", len(rows))
	}
	if err := svc.RunJudge(context.Background(), rows[0].ID); err != nil {
		t.Fatalf("RunJudge: %v", err)
	}
	if judgeCalls != 0 {
		t.Fatalf("Judge.Call must not be invoked when budget exhausted, got %d", judgeCalls)
	}
	got, _ := store.GetScorerResult(context.Background(), rows[0].ID)
	if got.Status != ScorerUnknown || got.BudgetError != "exceeded" || got.ErrorCode != ErrCodeBudgetExceeded {
		t.Fatalf("expected unknown+exceeded, got status=%s budget_error=%s code=%s", got.Status, got.BudgetError, got.ErrorCode)
	}
}
