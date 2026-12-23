package selfimprove

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/capability"
)

type siMembers struct {
	pool   []Reviewer
	login  map[string]string
	called int
}

func (m *siMembers) ReviewerPool(context.Context, string, string, []string) ([]Reviewer, error) {
	m.called++
	return m.pool, nil
}

func (m *siMembers) ResolveGitHubLogin(_ context.Context, r Reviewer) (string, error) {
	return m.login[r.ID], nil
}

type siPRAdapter struct {
	created  []PRRequest
	reviewed []string
	err      error
}

func (a *siPRAdapter) CreatePullRequest(_ context.Context, req PRRequest) (PRResult, error) {
	if a.err != nil {
		return PRResult{}, a.err
	}
	a.created = append(a.created, req)
	return PRResult{ID: "pr_1", Number: 12, URL: "https://github.com/acme/repo/pull/12", Repo: "acme/repo", Branch: req.Head}, nil
}

func (a *siPRAdapter) RequestReviewers(_ context.Context, _ string, _ int, logins []string) error {
	a.reviewed = append(a.reviewed, logins...)
	return nil
}

type siBenchmark struct {
	result EvalResult
	err    error
	calls  int
}

func (b *siBenchmark) Evaluate(context.Context, EvalRequest) (EvalResult, error) {
	b.calls++
	return b.result, b.err
}

func siResult() ResultInput {
	var r ResultInput
	r.Target = "definition"
	r.Title = "Fix quality scorer"
	r.SummaryMD = "Root cause: stale skill trigger"
	r.FilesChanged = []string{"skills/test/SKILL.md"}
	r.HarnessComponentsChanged = []HarnessComponent{ComponentSkill, ComponentRouter}
	r.DiffPatch = "diff --git a/skills/test/SKILL.md b/skills/test/SKILL.md\n"
	r.Validation.OK = true
	return r
}

func siRunningProposal(t *testing.T, mode string) (*Engine, *MemoryStore, Proposal) {
	t.Helper()
	now := time.Now().UTC()
	store := NewMemoryStore()
	siSeedFailures(t, store, "fac_1", "coder", 2, time.Hour, now)
	cfg := DefaultConfig()
	cfg.Enabled = true
	cfg.Mode = mode
	cfg.ReviewerType = ReviewerAdmins
	enq := &siEnqueuer{}
	e, _ := siEngine(store, cfg, []string{"test_quality"}, enq)
	e.Now = func() time.Time { return now }
	p := Proposal{
		ID: "imp_RUN1", WorkspaceID: "ws_1", FactoryID: "fac_1", WorkerSlug: "coder",
		Mode: mode, Trigger: "threshold", Status: StatusRunning,
		ReviewerType: ReviewerAdmins, CreatedBy: "usr_author",
		CreatedAt: now, UpdatedAt: now, RunID: "run_1", FailureCount: 2,
	}
	claim, err := store.ClaimFailures(context.Background(), "fac_1", "coder", []string{"test_quality"}, 50)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.CreateProposal(context.Background(), p, claim); err != nil {
		t.Fatal(err)
	}
	// F20-F2: the proposal's imp: budget line must exist before the eval
	// sub-ledger can be reserved.
	e.Budget.SetLimit("imp:"+p.ID, 100000)
	return e, store, p
}

func TestProcessResultConsoleAndApproval(t *testing.T) {
	e, store, _ := siRunningProposal(t, ModeConsole)
	cfg := DefaultConfig()
	cfg.Enabled = true
	p, err := e.ProcessResult(context.Background(), ProcessResultInput{
		ProposalID: "imp_RUN1", Config: cfg, Result: siResult(), PrincipalID: "usr_author",
	})
	if err != nil {
		t.Fatal(err)
	}
	if p.Status != StatusProposed || p.ApprovalID == "" {
		t.Fatalf("proposal = %+v", p)
	}
	a, err := e.Approval.Get(context.Background(), p.ApprovalID)
	if err != nil {
		t.Fatal(err)
	}
	if a.Action != ActionImprovement || a.RiskClass != capability.RiskWriteShared || a.TaskID != "imp:"+p.ID {
		t.Fatalf("approval contract wrong: %+v", a)
	}
	if !strings.Contains(p.ProposalMD, "## Regressions addressed") {
		t.Fatalf("proposal missing regression section: %s", p.ProposalMD)
	}
	if !strings.Contains(p.ProposalMD, "scor_coder_000001") || !strings.Contains(p.ProposalMD, "scor_coder_000002") {
		t.Fatal("proposal missing scorer link")
	}
	// Denial releases failures so the next tick can re-aggregate.
	ap, err := e.Approval.Get(context.Background(), p.ApprovalID)
	if err != nil {
		t.Fatal(err)
	}
	if err := ap.Deny("usr_reviewer", "insufficient", context.Background()); err != nil {
		t.Fatal(err)
	}
	_ = e.Approval.Update(context.Background(), ap)
	denied, err := e.HandleDecision(context.Background(), p.ID, ap)
	if err != nil || denied.Status != StatusRejected {
		t.Fatalf("denied = %+v err=%v", denied, err)
	}
	claims, _ := store.ListFailures(context.Background(), p.ID)
	if len(claims) != 0 {
		t.Fatalf("denied proposal did not release failures: %d", len(claims))
	}
	// Agent approver must be rejected by reviewer pool guard (403 in router).
	agent := auth.Principal{ID: "agt_bot", Kind: auth.KindAgent, Workspaces: []string{"ws_1"}}
	if IsEligibleDecider(agent, cfg.ReviewerType, nil, nil) {
		t.Fatal("agent must not be eligible decider")
	}
	// Fresh proposal: approve -> accepted, claim preserved (no re-aggregation).
	siSeedFailures(t, store, "fac_1", "reviewer", 2, time.Hour, time.Now().UTC())
	p2 := Proposal{
		ID: "imp_RUN2", WorkspaceID: "ws_1", FactoryID: "fac_1", WorkerSlug: "reviewer",
		Mode: ModeConsole, Trigger: "threshold", Status: StatusRunning,
		ReviewerType: ReviewerAdmins, CreatedBy: "usr_author",
		CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC(), RunID: "run_2",
	}
	claim2, err := store.ClaimFailures(context.Background(), "fac_1", "reviewer", []string{"test_quality"}, 50)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.CreateProposal(context.Background(), p2, claim2); err != nil {
		t.Fatal(err)
	}
	p, err = e.ProcessResult(context.Background(), ProcessResultInput{
		ProposalID: "imp_RUN2", Config: cfg, Result: siResult(), PrincipalID: "usr_author",
	})
	if err != nil {
		t.Fatal(err)
	}
	ap, err = e.Approval.Get(context.Background(), p.ApprovalID)
	if err != nil {
		t.Fatal(err)
	}
	if err := ap.Approve("usr_reviewer", "looks good", context.Background()); err != nil {
		t.Fatal(err)
	}
	_ = e.Approval.Update(context.Background(), ap)
	done, err := e.HandleDecision(context.Background(), p.ID, ap)
	if err != nil || done.Status != StatusAccepted || done.DecisionEvidenceID == "" {
		t.Fatalf("decision = %+v err=%v", done, err)
	}
	claims, _ = store.ListFailures(context.Background(), p.ID)
	if len(claims) != 2 {
		t.Fatalf("accepted proposal must keep claim, got %d", len(claims))
	}
}

func TestProcessResultDefinitionPRNoMerge(t *testing.T) {
	e, store, _ := siRunningProposal(t, ModeDefinitionPR)
	adapter := &siPRAdapter{}
	members := &siMembers{
		pool:  []Reviewer{{ID: "usr_rev", Email: "rev@example.com", Role: "admin", Active: true}},
		login: map[string]string{"usr_rev": "rev-gh"},
	}
	e.PRAdapter = adapter
	e.Members = members
	cfg := DefaultConfig()
	cfg.Enabled = true
	cfg.Mode = ModeDefinitionPR
	p, err := e.ProcessResult(context.Background(), ProcessResultInput{
		ProposalID: "imp_RUN1", Config: cfg, Result: siResult(), PrincipalID: "usr_author",
	})
	if err != nil {
		t.Fatal(err)
	}
	if p.Status != StatusPROpened || p.PRNumber != 12 || len(adapter.created) != 1 {
		t.Fatalf("PR flow = %+v created=%d", p, len(adapter.created))
	}
	if !strings.Contains(adapter.created[0].Body, "## Regressions addressed") {
		t.Fatal("PR body missing Regressions addressed")
	}
	if !strings.Contains(adapter.created[0].Body, "scor_coder_000001") || !strings.Contains(adapter.created[0].Body, "scor_coder_000002") {
		t.Fatalf("PR body missing scorer links: %s", adapter.created[0].Body)
	}
	if len(adapter.reviewed) != 1 || adapter.reviewed[0] != "rev-gh" {
		t.Fatalf("reviewers = %v", adapter.reviewed)
	}
	// Merged -> accepted; closed unmerged -> rejected (separate proposals not needed here).
	merged, err := e.HandlePRMerged(context.Background(), p.ID, "usr_rev")
	if err != nil || merged.Status != StatusAccepted {
		t.Fatalf("merged = %+v err=%v", merged, err)
	}
	// Accepted keeps claim.
	claims, _ := store.ListFailures(context.Background(), p.ID)
	if len(claims) != 2 {
		t.Fatal("accepted PR dropped claims")
	}
}

func TestRegressionGateFailClosed(t *testing.T) {
	// AC12 / R31: failing benchmark never opens a PR or console proposal.
	e, store, _ := siRunningProposal(t, ModeDefinitionPR)
	adapter := &siPRAdapter{}
	e.PRAdapter = adapter
	bench := &siBenchmark{result: EvalResult{
		BenchmarkRunID: "brun_1", BaselineScore: 0.8, CandidateScore: 0.7,
		Regressions: []string{"golden_task_1"},
		TotalTrials: 4, SucceededTrials: 4, Coverage: 1, CoverageComplete: true,
	}}
	e.Benchmark = bench
	cfg := DefaultConfig()
	cfg.Enabled = true
	cfg.Mode = ModeDefinitionPR
	cfg.RegressionGate = RegressionGate{Enabled: true, SuiteSlug: "implementation-bench", MaxCandidates: 1, MinScoreDelta: 0.05, MaxRegressions: 0, EvalBudgetUSD: 1.0}
	p, err := e.ProcessResult(context.Background(), ProcessResultInput{
		ProposalID: "imp_RUN1", Config: cfg, Result: siResult(), PrincipalID: "usr_author",
	})
	if err != nil {
		t.Fatal(err)
	}
	if p.Status != StatusFailed || p.FailureReason != "regression_gate_failed" {
		t.Fatalf("gate not fail-closed: %+v", p)
	}
	if p.EvalSummary == nil || p.BenchmarkRunID != "brun_1" || len(p.EvalSummary.Regressions) != 1 {
		t.Fatalf("eval summary missing: %+v", p.EvalSummary)
	}
	if len(adapter.created) != 0 || p.ApprovalID != "" {
		t.Fatal("failed gate opened PR or approval")
	}
	if bench.calls != 1 {
		t.Fatalf("benchmark calls = %d", bench.calls)
	}
	claims, _ := store.ListFailures(context.Background(), p.ID)
	if len(claims) != 0 {
		t.Fatalf("failed gate did not release failures: %d", len(claims))
	}
}

func TestRegressionGatePassAttachesComparison(t *testing.T) {
	e, _, _ := siRunningProposal(t, ModeDefinitionPR)
	adapter := &siPRAdapter{}
	e.PRAdapter = adapter
	e.Members = &siMembers{pool: []Reviewer{{ID: "usr_r", Role: "admin", Active: true}}, login: map[string]string{"usr_r": "r-gh"}}
	e.Benchmark = &siBenchmark{result: EvalResult{BenchmarkRunID: "brun_2", BaselineScore: 0.7, CandidateScore: 0.9, PassRateDelta: 0.1,
		TotalTrials: 4, SucceededTrials: 4, Coverage: 1, CoverageComplete: true}}
	cfg := DefaultConfig()
	cfg.Enabled = true
	cfg.Mode = ModeDefinitionPR
	cfg.RegressionGate = RegressionGate{Enabled: true, SuiteSlug: "implementation-bench", MaxCandidates: 1, MinScoreDelta: 0.05, MaxRegressions: 0, EvalBudgetUSD: 1.0}
	p, err := e.ProcessResult(context.Background(), ProcessResultInput{
		ProposalID: "imp_RUN1", Config: cfg, Result: siResult(), PrincipalID: "usr_author",
	})
	if err != nil {
		t.Fatal(err)
	}
	if p.Status != StatusPROpened || p.EvalSummary.ScoreDelta < 0.19 {
		t.Fatalf("gate pass = %+v", p)
	}
	if len(adapter.created) != 1 || !strings.Contains(adapter.created[0].Body, "## Evaluation comparison (Before vs After)") || !strings.Contains(adapter.created[0].Body, "## Regressions addressed") {
		t.Fatalf("PR body missing deterministic sections: %s", adapter.created[0].Body)
	}
}

func TestProcessResultInvalidHarnessComponentFails(t *testing.T) {
	e, _, _ := siRunningProposal(t, ModeConsole)
	in := siResult()
	in.HarnessComponentsChanged = []HarnessComponent{"secret_leak"}
	cfg := DefaultConfig()
	cfg.Enabled = true
	p, err := e.ProcessResult(context.Background(), ProcessResultInput{
		ProposalID: "imp_RUN1", Config: cfg, Result: in, PrincipalID: "usr_author",
	})
	if err != nil || p.Status != StatusFailed || !strings.Contains(p.FailureReason, "invalid_result_schema") {
		t.Fatalf("want invalid harness component failure, got %+v err=%v", p, err)
	}
}

func TestPRAdapterFailureReleases(t *testing.T) {
	e, store, _ := siRunningProposal(t, ModeDefinitionPR)
	e.PRAdapter = &siPRAdapter{err: errors.New("403 rate limited")}
	cfg := DefaultConfig()
	cfg.Enabled = true
	cfg.Mode = ModeDefinitionPR
	p, err := e.ProcessResult(context.Background(), ProcessResultInput{
		ProposalID: "imp_RUN1", Config: cfg, Result: siResult(), PrincipalID: "usr_author",
	})
	if err != nil || p.Status != StatusFailed || !strings.Contains(p.FailureReason, "pr_create_failed") {
		t.Fatalf("got %+v err=%v", p, err)
	}
	claims, _ := store.ListFailures(context.Background(), p.ID)
	if len(claims) != 0 {
		t.Fatal("failures not released on pr_create_failed")
	}
}
