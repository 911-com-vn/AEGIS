package selfimprove

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/aegis/aegis/internal/budget"
	"github.com/aegis/aegis/internal/capability"
)

// SkillDraftHook is notified when a self-improvement proposal is accepted so
// the gateway can propose a local skill candidate without auto-publishing (#73).
var SkillDraftHook func(ctx context.Context, p Proposal)

// ProcessResultInput carries the validated `aegis.improvement_result.v1` report
// produced by the follow-up self_improve.mjs run.
type ProcessResultInput struct {
	ProposalID  string
	Config      Config
	Result      ResultInput
	PrincipalID string
}

// ProcessResult consumes the follow-up run result, runs the optional F20-D9
// regression gate, and opens either a real GitHub PR (F19 adapter) or a console
// proposal with an approval-broker decision. It NEVER applies or merges.
func (e *Engine) ProcessResult(ctx context.Context, in ProcessResultInput) (Proposal, error) {
	p, err := e.Store.GetProposal(ctx, in.ProposalID)
	if err != nil {
		return Proposal{}, err
	}
	if p.Status != StatusRunning && p.Status != StatusEvaluating {
		return Proposal{}, fmt.Errorf("%w: %s -> proposed", ErrInvalidState, p.Status)
	}
	if in.Config.Mode != "" {
		p.Mode = in.Config.Mode
	}
	now := e.now()
	if !in.Result.Validation.OK {
		reason := "invalid_result_schema"
		if len(in.Result.Validation.Errors) > 0 {
			reason += ": " + strings.Join(in.Result.Validation.Errors, "; ")
		}
		return e.failProposal(ctx, p, in.PrincipalID, reason)
	}
	components := in.Result.HarnessComponentsChanged
	if len(components) == 0 {
		return e.failProposal(ctx, p, in.PrincipalID, "invalid_result_schema: harness_components_changed required")
	}
	for _, c := range components {
		if !validHarnessComponents[c] {
			return e.failProposal(ctx, p, in.PrincipalID, "invalid_result_schema: unknown harness component "+string(c))
		}
	}
	// F20-F2: candidates may only touch the harness allowlist. Golden
	// suites, scorers and the evaluator are immutable so a candidate cannot
	// weaken the benchmark it is being graded against.
	if err := ValidateCandidatePaths(in.Result.FilesChanged, in.Result.DiffPatch); err != nil {
		return e.failProposal(ctx, p, in.PrincipalID, "invalid_result_schema: "+err.Error())
	}
	diff := in.Result.DiffPatch
	if len(diff) > MaxDiffPatchBytes {
		diff = diff[:MaxDiffPatchBytes]
	}
	failures, err := e.Store.ListFailures(ctx, p.ID)
	if err != nil {
		return Proposal{}, err
	}
	p.RegressionSection = RenderRegressions(p.ID, failures)
	p.FailureCount = len(failures)
	if in.Result.Target == "app_code" {
		p.Target = "app_code"
	}
	p.Title = in.Result.Title
	p.SummaryMD = in.Result.SummaryMD
	p.FilesChanged = append([]string{}, in.Result.FilesChanged...)
	p.HarnessComponents = append([]HarnessComponent{}, components...)
	p.DiffPatch = diff
	p.BaseSHA = in.Result.HeadSHA

	// Fast Gemini Decision 2 pre-screen (~170ms, ~$0.0005) rejects obviously
	// unsafe or completely unrelated proposals before reserving $18+ eval budget.
	if e.Decision != nil && e.Decision.Enabled() && !e.Sovereign {
		pre := e.Decision.PreScreenSelfImprove(ctx, e.Sovereign, p.Title, p.SummaryMD, p.RegressionSection, p.DiffPatch)
		if pre.Reject {
			return e.failProposal(ctx, p, in.PrincipalID, fmt.Sprintf("prescreen_rejected: %s (conf=%.2f)", pre.Reason, pre.Confidence))
		}
	}

	evalComparison := ""
	if in.Config.RegressionGate.Enabled {
		if !CanTransition(p.Status, StatusEvaluating) {
			return e.failProposal(ctx, p, in.PrincipalID, "regression_gate_unavailable")
		}
		p.Status = StatusEvaluating
		p.UpdatedAt = now
		if err := e.Store.UpdateProposal(ctx, p); err != nil {
			return Proposal{}, err
		}
		if e.Benchmark == nil {
			return e.failProposal(ctx, p, in.PrincipalID, "regression_gate_failed: benchmark_runner_unavailable")
		}
		maxCandidates := in.Config.RegressionGate.MaxCandidates
		if maxCandidates < 1 {
			maxCandidates = 1
		}
		if maxCandidates > 3 {
			maxCandidates = 3
		}
		// F20-F2: eval budget must be a finite positive amount, strictly within
		// the remaining imp:<id> budget, and reserved on the sub-ledger
		// imp:<id>:eval (first-writer-wins) before any trial can spend.
		if e.Budget == nil {
			return e.failProposal(ctx, p, in.PrincipalID, "regression_gate_failed: eval_budget_unavailable")
		}
		parentTaskID := "imp:" + p.ID
		parentLimit := e.Budget.Limit(parentTaskID)
		if parentLimit <= 0 {
			return e.failProposal(ctx, p, in.PrincipalID, "regression_gate_failed: imp_budget_missing")
		}
		remaining := parentLimit
		if spender, ok := e.Budget.(interface{ Spent(string) int }); ok {
			remaining = parentLimit - spender.Spent(parentTaskID)
		}
		if remaining <= 0 {
			return e.failProposal(ctx, p, in.PrincipalID, "regression_gate_failed: imp_budget_exhausted")
		}
		evalBudget := in.Config.RegressionGate.EvalBudgetUSD
		if math.IsNaN(evalBudget) || math.IsInf(evalBudget, 0) || evalBudget < 0 {
			return e.failProposal(ctx, p, in.PrincipalID, "regression_gate_failed: eval_budget_invalid")
		}
		if evalBudget == 0 {
			evalBudget = in.Config.BudgetUSD
		}
		if math.IsNaN(evalBudget) || math.IsInf(evalBudget, 0) || evalBudget <= 0 {
			return e.failProposal(ctx, p, in.PrincipalID, "regression_gate_failed: eval_budget_missing")
		}
		evalTenths := budget.TenthsFromUSD(evalBudget)
		if evalTenths <= 0 {
			return e.failProposal(ctx, p, in.PrincipalID, "regression_gate_failed: eval_budget_invalid")
		}
		if evalTenths > remaining {
			return e.failProposal(ctx, p, in.PrincipalID, "regression_gate_failed: eval_budget_exceeds_imp")
		}
		subTaskID := parentTaskID + ":eval"
		e.Budget.SetLimit(subTaskID, evalTenths)
		subLimit := e.Budget.Limit(subTaskID)
		if subLimit <= 0 || subLimit > remaining {
			return e.failProposal(ctx, p, in.PrincipalID, "regression_gate_failed: eval_budget_unreserved")
		}
		eval, berr := e.Benchmark.Evaluate(ctx, EvalRequest{
			FactoryID:    p.FactoryID,
			SuiteSlug:    in.Config.RegressionGate.SuiteSlug,
			ProposalID:   p.ID,
			BaselineSHA:  p.BaseSHA,
			Candidates:   []string{diff},
			BudgetTenths: subLimit,
			ParentTaskID: parentTaskID,
			BudgetTaskID: subTaskID,
		})
		if berr != nil {
			return e.failProposal(ctx, p, in.PrincipalID, "regression_gate_failed: "+berr.Error())
		}
		summary := &EvalSummary{
			BaselineScore:    eval.BaselineScore,
			CandidateScore:   eval.CandidateScore,
			ScoreDelta:       eval.CandidateScore - eval.BaselineScore,
			PassRateDelta:    eval.PassRateDelta,
			CostDeltaTenths:  eval.CostDeltaTenths,
			DurationDeltaMS:  eval.DurationDeltaMS,
			Regressions:      append([]string{}, eval.Regressions...),
			SuiteSlug:        in.Config.RegressionGate.SuiteSlug,
			BenchmarkRunID:   eval.BenchmarkRunID,
			TotalTrials:      eval.TotalTrials,
			SucceededTrials:  eval.SucceededTrials,
			UnknownTrials:    eval.UnknownTrials,
			FailedTrials:     eval.FailedTrials,
			BlockedTrials:    eval.BlockedTrials,
			CancelledTrials:  eval.CancelledTrials,
			TimeoutTrials:    eval.TimeoutTrials,
			Coverage:         eval.Coverage,
			CoverageComplete: eval.CoverageComplete,
			FailReason:       eval.FailReason,
			EvaluatedAt:      e.now(),
		}
		p.EvalSummary = summary
		p.BenchmarkRunID = eval.BenchmarkRunID
		coverageErr := ValidateEvalCoverage(eval)
		if coverageErr != nil && summary.FailReason == "" {
			summary.FailReason = coverageErr.Error()
		}
		if coverageErr != nil || summary.ScoreDelta < in.Config.RegressionGate.MinScoreDelta || len(summary.Regressions) > in.Config.RegressionGate.MaxRegressions {
			p.Status = StatusFailed
			p.FailureReason = "regression_gate_failed"
			if coverageErr != nil {
				p.FailureReason += ": " + coverageErr.Error()
			}
			p.ClosedAt = &now
			p.UpdatedAt = now
			if err := e.Store.UpdateProposal(ctx, p); err != nil { // releases failures
				return Proposal{}, err
			}
			e.appendAudit(ctx, p, "self_improvement.regression_gate_failed", "failed", in.PrincipalID, "")
			return p, nil
		}
		evalComparison = RenderEvaluationComparison(*summary)
		if eval.CandidateDefinitionID != "" {
			p.SummaryMD += "\n\nMeasured as definition `" + eval.CandidateDefinitionID + "`. Once this is accepted, apply that definition to use it."
		}
		e.appendAudit(ctx, p, "self_improvement.regression_gate_passed", "ok", in.PrincipalID, "")
	}

	if p.Mode == ModeDefinitionPR {
		if e.PRAdapter == nil {
			// Degrade rather than lose evidence (§4.4 step 4).
			p.Mode = ModeConsole
			e.appendAudit(ctx, p, "self_improvement.degraded", "ok", in.PrincipalID, "")
		} else {
			opened, err := e.openPR(ctx, p, evalComparison, in.PrincipalID)
			if !errors.Is(err, ErrNoRepository) {
				return opened, err
			}
			p.Mode = ModeConsole
			e.appendAudit(ctx, p, "self_improvement.degraded", "ok", in.PrincipalID, "")
		}
	}
	return e.createConsoleProposal(ctx, p, evalComparison, in.Config, in.PrincipalID)
}

// ErrNoRepository means that the definition of the factory is not kept in Git.
var ErrNoRepository = errors.New("the definition of this factory is not in a repository")

func (e *Engine) openPR(ctx context.Context, p Proposal, evalComparison, principalID string) (Proposal, error) {
	body := RenderPRBody(p.SummaryMD+"\n\n```diff\n"+strings.ReplaceAll(p.DiffPatch, "```", "` ` `")+"\n```", evalComparison, p.RegressionSection, p.ID)
	pr, err := e.PRAdapter.CreatePullRequest(ctx, PRRequest{
		FactoryID: p.FactoryID, Diff: p.DiffPatch,
		Head: "aegis/improve-" + strings.TrimPrefix(p.ID, "imp_"), Title: p.Title, Body: body,
	})
	if errors.Is(err, ErrNoRepository) {
		return p, err
	}
	if err != nil {
		return e.failProposal(ctx, p, principalID, "pr_create_failed: "+err.Error())
	}
	p.PRID, p.PRNumber, p.PRURL = pr.ID, pr.Number, pr.URL
	if pr.Repo != "" {
		p.PRRepo = pr.Repo
	}
	if pr.Branch != "" {
		p.PRBranch = pr.Branch
	}
	reviewer, reqErr := e.requestPRReviewer(ctx, p)
	if reqErr != nil {
		e.appendAudit(ctx, p, "self_improvement.reviewer_unresolved", "failed", principalID, "")
	} else if reviewer != "" {
		p.Reviewer = reviewer
		e.appendAudit(ctx, p, "self_improvement.reviewer_requested", "ok", principalID, "")
	}
	p.Status = StatusPROpened
	now := e.now()
	p.PROpenedAt = &now
	p.UpdatedAt = now
	if err := e.Store.UpdateProposal(ctx, p); err != nil {
		return Proposal{}, err
	}
	e.appendAudit(ctx, p, "self_improvement.pr_opened", "ok", principalID, "")
	return p, nil
}

func (e *Engine) requestPRReviewer(ctx context.Context, p Proposal) (string, error) {
	if e.Members == nil || p.PRNumber == 0 || p.PRRepo == "" {
		return "", errors.New("reviewer_pool_unavailable")
	}
	pool, err := e.Members.ReviewerPool(ctx, p.WorkspaceID, p.ReviewerType, nil)
	if err != nil {
		return "", err
	}
	picked, err := SelectReviewer(pool, -1)
	if err != nil {
		return "", err
	}
	login, err := e.Members.ResolveGitHubLogin(ctx, picked)
	if err != nil || login == "" {
		return "", errors.New("reviewer_unresolved")
	}
	if err := e.PRAdapter.RequestReviewers(ctx, p.PRRepo, p.PRNumber, []string{login}); err != nil {
		return "", err
	}
	return login, nil
}

func (e *Engine) createConsoleProposal(ctx context.Context, p Proposal, evalComparison string, cfg Config, principalID string) (Proposal, error) {
	body := RenderPRBody(p.SummaryMD+"\n\n"+p.DiffPatch, evalComparison, p.RegressionSection, p.ID)
	p.ProposalMD = body
	if e.Approval == nil {
		return e.failProposal(ctx, p, principalID, "approval_broker_unavailable")
	}
	now := e.now()
	approvalID := e.newID("apr_")
	a := capability.Approval{
		ID:          approvalID,
		TaskID:      "imp:" + p.ID,
		RunID:       p.RunID,
		PrincipalID: p.CreatedBy, // creator cannot self-approve (AuthorizeDecision N4)
		WorkspaceID: p.WorkspaceID,
		Action:      ActionImprovement,
		RiskClass:   capability.RiskWriteShared,
		Payload: map[string]any{
			"proposal_id":   p.ID,
			"factory_id":    p.FactoryID,
			"target":        p.Target,
			"reviewer_type": cfg.ReviewerType,
		},
		State:     capability.ApprovalPending,
		CreatedAt: now,
		ExpiresAt: now.Add(DefaultApprovalTTLHours * time.Hour),
	}
	if err := e.Approval.Create(ctx, a); err != nil {
		return e.failProposal(ctx, p, principalID, "approval_create_failed: "+err.Error())
	}
	p.ApprovalID = approvalID
	p.Status = StatusProposed
	p.ProposedAt = &now
	p.UpdatedAt = now
	if err := e.Store.UpdateProposal(ctx, p); err != nil {
		return Proposal{}, err
	}
	e.appendAudit(ctx, p, "self_improvement.proposed", "ok", principalID, "")
	return p, nil
}

// HandlePRMerged / HandlePRClosed translate F19 normalized PR events (§4.4).
func (e *Engine) HandlePRMerged(ctx context.Context, proposalID, decidedBy string) (Proposal, error) {
	return e.decide(ctx, proposalID, StatusAccepted, decidedBy, "", "")
}

func (e *Engine) HandlePRClosed(ctx context.Context, proposalID, decidedBy, reason string) (Proposal, error) {
	return e.decide(ctx, proposalID, StatusRejected, decidedBy, reason, "")
}

// HandleDecision propagates the F5 approval broker decision (§4.5). The
// approval must be the one bound to this proposal (F20-F3): a forged or
// stale approval id cannot move a proposal across the review gate.
func (e *Engine) HandleDecision(ctx context.Context, proposalID string, a capability.Approval) (Proposal, error) {
	p, err := e.Store.GetProposal(ctx, proposalID)
	if err != nil {
		return Proposal{}, err
	}
	if a.ID != "" && p.ApprovalID != a.ID {
		return Proposal{}, fmt.Errorf("%w: approval %s is not bound to proposal %s (has %s)", ErrInvalidState, a.ID, p.ID, p.ApprovalID)
	}
	if a.Action != "" && a.Action != ActionImprovement {
		return Proposal{}, fmt.Errorf("%w: approval action %q is not %q", ErrInvalidState, a.Action, ActionImprovement)
	}
	if a.TaskID != "" && a.TaskID != "imp:"+p.ID {
		return Proposal{}, fmt.Errorf("%w: approval task %q does not match proposal %s", ErrInvalidState, a.TaskID, p.ID)
	}
	if a.WorkspaceID != "" && p.WorkspaceID != "" && a.WorkspaceID != p.WorkspaceID {
		return Proposal{}, fmt.Errorf("%w: approval workspace does not match proposal workspace", ErrInvalidState)
	}
	status := StatusRejected
	if a.State == capability.ApprovalApproved {
		status = StatusAccepted
	} else if a.State == capability.ApprovalExpired {
		return e.Expire(ctx, proposalID)
	}
	return e.decide(ctx, proposalID, status, a.DecisionBy, a.DecisionReason, a.ID)
}

func (e *Engine) decide(ctx context.Context, proposalID, status, decidedBy, reason, approvalID string) (Proposal, error) {
	p, err := e.Store.GetProposal(ctx, proposalID)
	if err != nil {
		return Proposal{}, err
	}
	if !CanTransition(p.Status, status) {
		return Proposal{}, fmt.Errorf("%w: %s -> %s", ErrInvalidState, p.Status, status)
	}
	now := e.now()
	p.Status = status
	p.DecidedBy = decidedBy
	p.DecisionReason = reason
	p.DecidedAt = &now
	p.ClosedAt = &now
	p.UpdatedAt = now
	if approvalID != "" {
		p.DecisionEvidenceID = e.newID("dev_")
		p.DecisionEvidence = map[string]any{
			"approval_id": approvalID, "decision": status, "decided_by": decidedBy, "reason": reason,
		}
	}
	action := "self_improvement.reviewed"
	if status == StatusAccepted {
		action = "self_improvement.pr_merged"
		if p.Mode == ModeConsole {
			action = "self_improvement.reviewed"
		}
	} else {
		action = "self_improvement.pr_closed"
		if p.Mode == ModeConsole {
			action = "self_improvement.reviewed"
		}
	}
	if err := e.Store.UpdateProposal(ctx, p); err != nil { // rejected releases failures, accepted keeps claim
		return Proposal{}, err
	}
	if e.OnDecided != nil {
		e.OnDecided(ctx, p)
	}
	if status == StatusAccepted && SkillDraftHook != nil {
		SkillDraftHook(ctx, p)
	}
	e.appendAudit(ctx, p, action, "ok", decidedBy, approvalID)
	return p, nil
}

func (e *Engine) Expire(ctx context.Context, proposalID string) (Proposal, error) {
	p, err := e.Store.GetProposal(ctx, proposalID)
	if err != nil {
		return Proposal{}, err
	}
	if !CanTransition(p.Status, StatusExpired) {
		return Proposal{}, fmt.Errorf("%w: %s -> expired", ErrInvalidState, p.Status)
	}
	now := e.now()
	p.Status = StatusExpired
	p.ClosedAt = &now
	p.UpdatedAt = now
	if err := e.Store.UpdateProposal(ctx, p); err != nil {
		return Proposal{}, err
	}
	e.appendAudit(ctx, p, "self_improvement.expired", "ok", "", "")
	return p, nil
}

func (e *Engine) Cancel(ctx context.Context, proposalID, by string) (Proposal, error) {
	p, err := e.Store.GetProposal(ctx, proposalID)
	if err != nil {
		return Proposal{}, err
	}
	if !CanTransition(p.Status, StatusCancelled) {
		return Proposal{}, fmt.Errorf("%w: %s -> cancelled", ErrInvalidState, p.Status)
	}
	now := e.now()
	p.Status = StatusCancelled
	p.DecidedBy = by
	p.ClosedAt = &now
	p.UpdatedAt = now
	if err := e.Store.UpdateProposal(ctx, p); err != nil {
		return Proposal{}, err
	}
	e.appendAudit(ctx, p, "self_improvement.cancelled", "ok", by, "")
	return p, nil
}

func (e *Engine) Fail(ctx context.Context, proposalID, by, reason string) (Proposal, error) {
	p, err := e.Store.GetProposal(ctx, proposalID)
	if err != nil {
		return Proposal{}, err
	}
	return e.failProposal(ctx, p, by, reason)
}

func (e *Engine) failProposal(ctx context.Context, p Proposal, principalID, reason string) (Proposal, error) {
	if !CanTransition(p.Status, StatusFailed) {
		return Proposal{}, fmt.Errorf("%w: %s -> failed", ErrInvalidState, p.Status)
	}
	now := e.now()
	p.Status = StatusFailed
	p.FailureReason = reason
	p.ClosedAt = &now
	p.UpdatedAt = now
	if err := e.Store.UpdateProposal(ctx, p); err != nil { // releases failures
		return Proposal{}, err
	}
	e.appendAudit(ctx, p, "self_improvement.failed", "failed", principalID, "")
	return p, nil
}
