package selfimprove

import (
	"context"
	"errors"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/budget"
)

// ---- F20-F1: improvement runs go through the F17 security floor ------------

type f20Preparer struct {
	calls int
	in    PrepareInput
	out   PrepareOutput
	err   error
}

func (p *f20Preparer) PrepareImprovement(_ context.Context, in PrepareInput) (PrepareOutput, error) {
	p.calls++
	p.in = in
	return p.out, p.err
}

func f20TickEngine(t *testing.T, cfg Config) (*Engine, *MemoryStore, *siEnqueuer, time.Time) {
	t.Helper()
	if cfg.FailedRunThreshold <= 0 || cfg.FailedRunThreshold > 2 {
		cfg.FailedRunThreshold = 2
	}
	now := time.Now().UTC()
	store := NewMemoryStore()
	siSeedFailures(t, store, "fac_1", "coder", 2, time.Hour, now)
	enq := &siEnqueuer{}
	e, _ := siEngine(store, cfg, []string{"test_quality"}, enq)
	e.Now = func() time.Time { return now }
	return e, store, enq, now
}

func f20TickInput(trigger string) TickInput {
	return TickInput{
		WorkspaceID: "ws_1", FactoryID: "fac_1", Trigger: trigger,
		Principal: auth.Principal{ID: "usr_alice", Kind: auth.KindHuman, Workspaces: []string{"ws_1"}},
	}
}

func TestF20F1DispatchUsesPreparedFloor(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Enabled = true
	cfg.BudgetUSD = 2.0
	e, _, enq, _ := f20TickEngine(t, cfg)
	prep := &f20Preparer{out: PrepareOutput{
		Engine: "claude", Model: "floor-model", Profile: "readonly",
		Isolation: "gvisor", EgressBroker: true, WorkloadToken: "wjt_floor",
		WorkerInvocationID: "winv_floor", RunnerLabels: []string{"linux-standard"},
	}}
	e.Prepare = prep
	proposals, _, err := e.Tick(context.Background(), f20TickInput("threshold"))
	if err != nil || len(proposals) != 1 || len(enq.tasks) != 1 {
		t.Fatalf("tick err=%v proposals=%d tasks=%d", err, len(proposals), len(enq.tasks))
	}
	if prep.calls != 1 || prep.in.FactoryID != "fac_1" || prep.in.RunID == "" || prep.in.TaskID != "imp:"+proposals[0].ID {
		t.Fatalf("prepare input wrong: %+v", prep.in)
	}
	task := enq.tasks[0]
	if !task.EgressBroker || task.Isolation != "gvisor" || task.Profile != "readonly" ||
		task.WorkloadToken != "wjt_floor" || task.WorkerInvocationID != "winv_floor" || task.Model != "floor-model" {
		t.Fatalf("dispatch payload missing floor: %+v", task)
	}
	if !containsString(task.RunnerLabels, "isolation:gvisor") || !containsString(task.RunnerLabels, "linux-standard") {
		t.Fatalf("runner labels = %v", task.RunnerLabels)
	}
	floor, _ := task.Context["security_floor"].(map[string]any)
	if floor["egress_broker"] != true || floor["isolation"] != "gvisor" || floor["profile"] != "readonly" {
		t.Fatalf("security_floor context = %+v", task.Context["security_floor"])
	}
}

func TestF20F1PrepareFailClosed(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Enabled = true
	cfg.BudgetUSD = 2.0
	cases := []struct {
		name string
		out  PrepareOutput
		err  error
	}{
		{"egress_disabled", PrepareOutput{Engine: "claude", EgressBroker: false, WorkloadToken: "t"}, nil},
		{"missing_token", PrepareOutput{Engine: "claude", EgressBroker: true, WorkloadToken: "  "}, nil},
		{"prepare_error", PrepareOutput{}, errors.New("floor denied")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e, store, enq, _ := f20TickEngine(t, cfg)
			e.Prepare = &f20Preparer{out: tc.out, err: tc.err}
			proposals, _, err := e.Tick(context.Background(), f20TickInput("threshold"))
			if err != nil {
				t.Fatalf("tick error should be per-worker failure, not fatal: %v", err)
			}
			if len(enq.tasks) != 0 {
				t.Fatalf("fail-closed prepared run was enqueued: %+v", enq.tasks[0])
			}
			_ = proposals
			items, _, _ := store.ListProposals(context.Background(), "fac_1", "", "", "", 10)
			if len(items) != 1 || items[0].Status != StatusFailed || !strings.Contains(items[0].FailureReason, "prepare_failed") {
				t.Fatalf("stored proposal = %+v", items)
			}
		})
	}
}

func TestF20F1NilPreparerStillForcesEgressBroker(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Enabled = true
	cfg.BudgetUSD = 2.0
	e, _, enq, _ := f20TickEngine(t, cfg)
	if _, _, err := e.Tick(context.Background(), f20TickInput("threshold")); err != nil {
		t.Fatal(err)
	}
	if len(enq.tasks) != 1 {
		t.Fatalf("tasks = %d", len(enq.tasks))
	}
	task := enq.tasks[0]
	if !task.EgressBroker || task.Isolation != "container" || task.Profile != "" || task.WorkloadToken != "" {
		t.Fatalf("safe default envelope wrong: %+v", task)
	}
	if !containsString(task.RunnerLabels, "isolation:container") {
		t.Fatalf("labels = %v", task.RunnerLabels)
	}
}

// ---- F20-F2: candidate path allowlist --------------------------------------

func TestF20F2CandidatePathAllowlist(t *testing.T) {
	allowed := [][]string{
		{"workers/coder/worker.md"},
		{"skills/review/SKILL.md"},
		{"routers/impl.yaml"},
		{"self-improvement/agent.md"},
	}
	for _, files := range allowed {
		if err := ValidateCandidatePaths(files, ""); err != nil {
			t.Fatalf("allowed path %v rejected: %v", files, err)
		}
	}
	rejected := [][]string{
		{"benchmarks/golden/tasks.yaml"},
		{"scorers/test_quality/scorer.md"},
		{"evaluator/rules.yaml"},
		{"internal/factory/eval/report.go"},
		{".github/workflows/ci.yml"},
		{"../benchmarks/golden/tasks.yaml"},
		{"/workers/coder/worker.md"},
		{"workers\\coder\\worker.md"},
		{"workers/coder/evaluator.yaml"},
		{"app/main.go"},
		{},
	}
	for _, files := range rejected {
		if err := ValidateCandidatePaths(files, ""); err == nil {
			t.Fatalf("protected/invalid path %v was accepted", files)
		}
	}
	// A diff touching a protected path must be rejected even when
	// files_changed only lists an allowlisted file.
	diff := "diff --git a/workers/coder/worker.md b/workers/coder/worker.md\n" +
		"--- a/benchmarks/golden/tasks.yaml\n+++ b/benchmarks/golden/tasks.yaml\n"
	if err := ValidateCandidatePaths([]string{"workers/coder/worker.md"}, diff); err == nil {
		t.Fatal("protected path hidden in diff was accepted")
	}
}

func TestF20F2ProcessResultRejectsProtectedPath(t *testing.T) {
	e, _, _ := siRunningProposal(t, ModeConsole)
	bench := &siBenchmark{result: EvalResult{TotalTrials: 4, SucceededTrials: 4, Coverage: 1, CoverageComplete: true}}
	e.Benchmark = bench
	in := siResult()
	in.FilesChanged = []string{"benchmarks/golden/tasks.yaml"}
	in.DiffPatch = "diff --git a/benchmarks/golden/tasks.yaml b/benchmarks/golden/tasks.yaml\n"
	cfg := DefaultConfig()
	cfg.Enabled = true
	cfg.RegressionGate = RegressionGate{Enabled: true, SuiteSlug: "suite", MaxCandidates: 1, EvalBudgetUSD: 1.0}
	p, err := e.ProcessResult(context.Background(), ProcessResultInput{
		ProposalID: "imp_RUN1", Config: cfg, Result: in, PrincipalID: "usr_author",
	})
	if err != nil {
		t.Fatal(err)
	}
	if p.Status != StatusFailed || !strings.Contains(p.FailureReason, "invalid_result_schema") {
		t.Fatalf("protected path not rejected: %+v", p)
	}
	if bench.calls != 0 {
		t.Fatalf("benchmark was called for a protected candidate: %d", bench.calls)
	}
}

// ---- F20-F2: regression gate fail-closed coverage + eval budget ------------

type f20EvalRecorder struct {
	req    EvalRequest
	result EvalResult
	calls  int
}

func (b *f20EvalRecorder) Evaluate(_ context.Context, req EvalRequest) (EvalResult, error) {
	b.calls++
	b.req = req
	return b.result, nil
}

func TestF20F2RegressionGateCoverageFailClosed(t *testing.T) {
	variants := map[string]EvalResult{
		"zero_value": {},
		"unknown":    {TotalTrials: 4, SucceededTrials: 3, UnknownTrials: 1, Coverage: 1, CoverageComplete: true},
		"failed":     {TotalTrials: 4, SucceededTrials: 3, FailedTrials: 1, Coverage: 1, CoverageComplete: true},
		"blocked":    {TotalTrials: 4, SucceededTrials: 3, BlockedTrials: 1, Coverage: 1, CoverageComplete: true},
		"cancelled":  {TotalTrials: 4, SucceededTrials: 3, CancelledTrials: 1, Coverage: 1, CoverageComplete: true},
		"timeout":    {TotalTrials: 4, SucceededTrials: 3, TimeoutTrials: 1, Coverage: 1, CoverageComplete: true},
		"partial":    {TotalTrials: 4, SucceededTrials: 4, Coverage: 0.5, CoverageComplete: false},
		"mismatch":   {TotalTrials: 4, SucceededTrials: 3, Coverage: 1, CoverageComplete: true},
		"failreason": {TotalTrials: 4, SucceededTrials: 4, Coverage: 1, CoverageComplete: true, FailReason: "judge_timeout"},
	}
	for name, variant := range variants {
		t.Run(name, func(t *testing.T) {
			e, _, _ := siRunningProposal(t, ModeConsole)
			bench := &f20EvalRecorder{result: variant}
			e.Benchmark = bench
			cfg := DefaultConfig()
			cfg.Enabled = true
			cfg.RegressionGate = RegressionGate{
				Enabled: true, SuiteSlug: "golden", MaxCandidates: 1,
				MinScoreDelta: 0, MaxRegressions: 10, EvalBudgetUSD: 1.0,
			}
			p, err := e.ProcessResult(context.Background(), ProcessResultInput{
				ProposalID: "imp_RUN1", Config: cfg, Result: siResult(), PrincipalID: "usr_author",
			})
			if err != nil {
				t.Fatal(err)
			}
			if p.Status != StatusFailed || !strings.Contains(p.FailureReason, "regression_gate_failed") {
				t.Fatalf("coverage variant %s did not fail closed: status=%s reason=%q", name, p.Status, p.FailureReason)
			}
			if p.ApprovalID != "" {
				t.Fatal("failed gate created an approval")
			}
			if p.EvalSummary == nil || p.EvalSummary.FailReason == "" {
				t.Fatalf("eval summary missing fail reason: %+v", p.EvalSummary)
			}
		})
	}
}

func TestF20F2EvalBudgetBoundsAndSubLedger(t *testing.T) {
	// Invalid/non-finite eval budgets fail closed before calling the benchmark.
	for name, v := range map[string]float64{
		"nan": math.NaN(), "inf": math.Inf(1), "negative": -1,
	} {
		t.Run(name, func(t *testing.T) {
			e, _, _ := siRunningProposal(t, ModeConsole)
			bench := &f20EvalRecorder{result: EvalResult{}}
			e.Benchmark = bench
			cfg := DefaultConfig()
			cfg.Enabled = true
			cfg.RegressionGate = RegressionGate{Enabled: true, SuiteSlug: "golden", EvalBudgetUSD: v}
			p, err := e.ProcessResult(context.Background(), ProcessResultInput{
				ProposalID: "imp_RUN1", Config: cfg, Result: siResult(), PrincipalID: "usr_author",
			})
			if err != nil || p.Status != StatusFailed || !strings.Contains(p.FailureReason, "eval_budget") {
				t.Fatalf("variant %s = %+v err=%v", name, p, err)
			}
			if bench.calls != 0 {
				t.Fatal("benchmark called with invalid eval budget")
			}
		})
	}

	t.Run("missing_imp_limit", func(t *testing.T) {
		e, _, _ := siRunningProposal(t, ModeConsole)
		e.Budget = budget.NewInMemoryTaskBudget()
		bench := &f20EvalRecorder{}
		e.Benchmark = bench
		cfg := DefaultConfig()
		cfg.Enabled = true
		cfg.RegressionGate = RegressionGate{Enabled: true, SuiteSlug: "golden", EvalBudgetUSD: 1.0}
		p, err := e.ProcessResult(context.Background(), ProcessResultInput{
			ProposalID: "imp_RUN1", Config: cfg, Result: siResult(), PrincipalID: "usr_author",
		})
		if err != nil || p.Status != StatusFailed || !strings.Contains(p.FailureReason, "imp_budget_missing") {
			t.Fatalf("missing imp limit = %+v err=%v", p, err)
		}
		if bench.calls != 0 {
			t.Fatal("benchmark called without imp budget")
		}
	})

	t.Run("exceeds_remaining", func(t *testing.T) {
		e, _, _ := siRunningProposal(t, ModeConsole)
		tb := budget.NewInMemoryTaskBudget()
		tb.SetLimit("imp:imp_RUN1", 500) // $0.50 in tenths
		e.Budget = tb
		bench := &f20EvalRecorder{}
		e.Benchmark = bench
		cfg := DefaultConfig()
		cfg.Enabled = true
		cfg.RegressionGate = RegressionGate{Enabled: true, SuiteSlug: "golden", EvalBudgetUSD: 1.0}
		p, err := e.ProcessResult(context.Background(), ProcessResultInput{
			ProposalID: "imp_RUN1", Config: cfg, Result: siResult(), PrincipalID: "usr_author",
		})
		if err != nil || p.Status != StatusFailed || !strings.Contains(p.FailureReason, "eval_budget_exceeds_imp") {
			t.Fatalf("exceeds remaining = %+v err=%v", p, err)
		}
		if bench.calls != 0 {
			t.Fatal("benchmark called above remaining imp budget")
		}
		if tb.Limit("imp:imp_RUN1:eval") != 0 {
			t.Fatalf("sub-ledger must not be reserved on rejection: %d", tb.Limit("imp:imp_RUN1:eval"))
		}
	})

	t.Run("remaining_after_spend_and_sub_ledger", func(t *testing.T) {
		e, _, _ := siRunningProposal(t, ModeConsole)
		tb := budget.NewInMemoryTaskBudget()
		tb.SetLimit("imp:imp_RUN1", 2000)
		if err := tb.TryCharge(context.Background(), "imp:imp_RUN1", 1500); err != nil {
			t.Fatal(err)
		}
		e.Budget = tb
		bench := &f20EvalRecorder{result: EvalResult{
			BenchmarkRunID: "brun_budget", BaselineScore: 0.7, CandidateScore: 0.9,
			TotalTrials: 4, SucceededTrials: 4, Coverage: 1, CoverageComplete: true,
		}}
		e.Benchmark = bench
		// $1.00 eval > remaining $0.50 -> rejected before the benchmark.
		cfg := DefaultConfig()
		cfg.Enabled = true
		cfg.RegressionGate = RegressionGate{Enabled: true, SuiteSlug: "golden", MinScoreDelta: 0.05, EvalBudgetUSD: 1.0}
		p, err := e.ProcessResult(context.Background(), ProcessResultInput{
			ProposalID: "imp_RUN1", Config: cfg, Result: siResult(), PrincipalID: "usr_author",
		})
		if err != nil || p.Status != StatusFailed || !strings.Contains(p.FailureReason, "eval_budget_exceeds_imp") || bench.calls != 0 {
			t.Fatalf("spent remaining check = %+v calls=%d err=%v", p, bench.calls, err)
		}
		// $0.40 eval fits remaining $0.50 and reserves imp:<id>:eval.
		cfg.RegressionGate.EvalBudgetUSD = 0.4
		e2, _, _ := siRunningProposal(t, ModeDefinitionPR)
		cfg.Mode = ModeDefinitionPR
		e2.PRAdapter = &siPRAdapter{}
		e2.Members = &siMembers{pool: []Reviewer{{ID: "usr_r", Role: "admin", Active: true}}, login: map[string]string{"usr_r": "r-gh"}}
		bench2 := &f20EvalRecorder{result: EvalResult{
			BenchmarkRunID: "brun_budget_ok", BaselineScore: 0.7, CandidateScore: 0.9,
			TotalTrials: 4, SucceededTrials: 4, Coverage: 1, CoverageComplete: true,
		}}
		e2.Benchmark = bench2
		// e2's proposal has the same imp_RUN1 id but a higher limit from helper;
		// reuse the dedicated budget with enough remaining for this check.
		tb2 := budget.NewInMemoryTaskBudget()
		tb2.SetLimit("imp:imp_RUN1", 5000)
		if err := tb2.TryCharge(context.Background(), "imp:imp_RUN1", 4600); err != nil {
			t.Fatal(err)
		}
		e2.Budget = tb2
		p2, err := e2.ProcessResult(context.Background(), ProcessResultInput{
			ProposalID: "imp_RUN1", Config: cfg, Result: siResult(), PrincipalID: "usr_author",
		})
		if err != nil || p2.Status != StatusPROpened {
			t.Fatalf("budgeted gate pass = %+v err=%v", p2, err)
		}
		if bench2.calls != 1 || bench2.req.BudgetTenths != 400 || bench2.req.BudgetTaskID != "imp:imp_RUN1:eval" || bench2.req.ParentTaskID != "imp:imp_RUN1" {
			t.Fatalf("eval request budget = %+v", bench2.req)
		}
		if got := tb2.Limit("imp:imp_RUN1:eval"); got != 400 {
			t.Fatalf("sub-ledger limit = %d, want 400", got)
		}
		if p2.EvalSummary == nil || !p2.EvalSummary.CoverageComplete || p2.EvalSummary.TotalTrials != 4 {
			t.Fatalf("eval summary = %+v", p2.EvalSummary)
		}
	})
}

// ---- F20-F4: cooldown, daily caps, manual rate limit -----------------------

func TestF20F4CooldownAfterTerminalAndManualRate(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Enabled = true
	cfg.BudgetUSD = 2.0
	e, _, enq, now := f20TickEngine(t, cfg)
	proposals, _, err := e.Tick(context.Background(), f20TickInput("threshold"))
	if err != nil || len(proposals) != 1 {
		t.Fatalf("first tick = %v err=%v", proposals, err)
	}
	if _, err := e.Fail(context.Background(), proposals[0].ID, "usr_bob", "rejected by gate"); err != nil {
		t.Fatal(err)
	}
	// Immediately after failure the worker is in cooldown.
	again, _, err := e.Tick(context.Background(), f20TickInput("threshold"))
	if err != nil || len(again) != 0 || len(enq.tasks) != 1 {
		t.Fatalf("cooldown not enforced: proposals=%d tasks=%d err=%v", len(again), len(enq.tasks), err)
	}
	now = now.Add(MinCooldown - time.Second)
	e.Now = func() time.Time { return now }
	again, _, err = e.Tick(context.Background(), f20TickInput("threshold"))
	if err != nil || len(again) != 0 || len(enq.tasks) != 1 {
		t.Fatalf("cooldown released too early: proposals=%d tasks=%d err=%v", len(again), len(enq.tasks), err)
	}
	now = now.Add(2 * time.Second)
	e.Now = func() time.Time { return now }
	again, _, err = e.Tick(context.Background(), f20TickInput("threshold"))
	if err != nil || len(again) != 1 || len(enq.tasks) != 2 {
		t.Fatalf("cooldown did not release after 6h: proposals=%d tasks=%d err=%v", len(again), len(enq.tasks), err)
	}
}

func TestF20F4ManualRateLimited(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Enabled = true
	cfg.BudgetUSD = 2.0
	e, _, enq, now := f20TickEngine(t, cfg)
	if _, _, err := e.Tick(context.Background(), f20TickInput("manual")); err != nil {
		t.Fatal(err)
	}
	_, _, err := e.Tick(context.Background(), f20TickInput("manual"))
	var qe *QuotaError
	if !errors.As(err, &qe) || qe.Code != "self_improvement.rate_limited" || qe.RetryAfter <= 0 {
		t.Fatalf("manual rate limit err = %v", err)
	}
	now = now.Add(DefaultManualRateLimit + time.Second)
	e.Now = func() time.Time { return now }
	if _, _, err := e.Tick(context.Background(), f20TickInput("manual")); err != nil {
		// Active proposal still blocks a duplicate, but rate limit must pass.
		t.Fatalf("manual tick after rate window: %v", err)
	}
	if len(enq.tasks) != 1 {
		t.Fatalf("duplicate manual run enqueued: %d", len(enq.tasks))
	}
}

func TestF20F4DailyProposalCapPerFactory(t *testing.T) {
	now := time.Now().UTC()
	store := NewMemoryStore()
	for _, w := range []string{"coder", "reviewer", "writer"} {
		siSeedFailures(t, store, "fac_1", w, 2, time.Hour, now)
	}
	cfg := DefaultConfig()
	cfg.Enabled = true
	cfg.BudgetUSD = 2.0
	cfg.FailedRunThreshold = 2
	enq := &siEnqueuer{}
	e, _ := siEngine(store, cfg, []string{"test_quality"}, enq)
	e.Now = func() time.Time { return now }
	e.DailyProposalCap = 2
	proposals, _, err := e.Tick(context.Background(), f20TickInput("threshold"))
	if err != nil {
		t.Fatal(err)
	}
	if len(proposals) != 2 || len(enq.tasks) != 2 {
		t.Fatalf("daily cap overshot: proposals=%d tasks=%d", len(proposals), len(enq.tasks))
	}
	// Manual run reports the cap as a 429-mappable error.
	now = now.Add(2 * time.Minute)
	e.Now = func() time.Time { return now }
	_, _, err = e.Tick(context.Background(), f20TickInput("manual"))
	var qe *QuotaError
	if !errors.As(err, &qe) || qe.Code != "self_improvement.daily_proposal_cap" {
		t.Fatalf("manual over cap err = %v", err)
	}
}

func TestF20F4DailyBudgetCap(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Enabled = true
	cfg.BudgetUSD = 2.0
	e, _, enq, _ := f20TickEngine(t, cfg)
	tb := budget.NewInMemoryTaskBudget()
	e.Budget = tb
	e.DailyBudgetUSD = 1.0 // 1000 tenths
	proposals, _, err := e.Tick(context.Background(), f20TickInput("threshold"))
	if err != nil || len(proposals) != 1 {
		t.Fatalf("tick = %v err=%v", proposals, err)
	}
	if err := tb.TryCharge(context.Background(), "imp:"+proposals[0].ID, 1000); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Fail(context.Background(), proposals[0].ID, "usr_bob", "no"); err != nil {
		t.Fatal(err)
	}
	now := e.Now().Add(MinCooldown + time.Second)
	e.Now = func() time.Time { return now }
	again, _, err := e.Tick(context.Background(), f20TickInput("threshold"))
	if err != nil || len(again) != 0 || len(enq.tasks) != 1 {
		t.Fatalf("daily budget cap not enforced: proposals=%d tasks=%d err=%v", len(again), len(enq.tasks), err)
	}
	_, _, err = e.Tick(context.Background(), f20TickInput("manual"))
	var qe *QuotaError
	if !errors.As(err, &qe) || qe.Code != "self_improvement.daily_budget_cap" {
		t.Fatalf("manual over daily budget err = %v", err)
	}
}
