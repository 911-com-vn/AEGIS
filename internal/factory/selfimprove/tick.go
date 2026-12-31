package selfimprove

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/budget"
	"github.com/aegis/aegis/internal/decision"
	"github.com/aegis/aegis/internal/queue"
)

// ConfigResolver returns the active x-aegis.selfImprovement config, the opt-in
// scorer slugs and the optional agent.md guidance for a factory.
type ConfigResolver func(ctx context.Context, factoryID string) (Config, []string, AgentGuidance, error)

// Engine orchestrates aggregation, dispatch, candidate evaluation and proposals.
// R27: it never mutates factory definitions or merges GitHub PRs.
type Engine struct {
	Store     Store
	Resolve   ConfigResolver
	Enqueuer  Enqueuer
	Budget    BudgetSetter
	Ledger    audit.Ledger
	Members   MemberProvider
	PRAdapter GitPRAdapter
	Approval  ApprovalStore
	Benchmark BenchmarkRunner
	// Prepare resolves the F17 security floor (isolation, egressBroker,
	// workload token, profile, readonly/sovereign) for every improvement run
	// (F20-F1). When nil, dispatch still forces egressBroker=true and fails
	// closed at the node because no workload token is issued.
	Prepare   ImprovementPreparer
	IDFactory func() string
	Now       func() time.Time
	// OnDecided, when set, hears of each proposal that was accepted or rejected.
	OnDecided func(ctx context.Context, p Proposal)

	// F20-F4 cost-abuse guards. Zero values fall back to the normative
	// defaults (cooldown >= 6h, 10 proposals/24h/factory, USD 20/24h/factory,
	// manual Run now >= 60s apart).
	Cooldown         time.Duration
	DailyProposalCap int
	DailyBudgetUSD   float64
	ManualRateLimit  time.Duration

	// Decision, when enabled and not Sovereign, runs a fast (~170ms)
	// Gemini Decision 2 pre-screen before reserving RegressionGate eval budget.
	Decision  *decision.Client
	Sovereign bool
}

func (e *Engine) now() time.Time {
	if e.Now != nil {
		return e.Now().UTC()
	}
	return time.Now().UTC()
}

func (e *Engine) newID(prefix string) string {
	if e.IDFactory != nil {
		return prefix + e.IDFactory()
	}
	return prefix + NewULID(e.now())
}

func (e *Engine) appendAudit(ctx context.Context, p Proposal, action, outcome, principalID, approvalID string) {
	if e.Ledger == nil {
		return
	}
	_, _ = e.Ledger.Append(ctx, audit.Event{
		OccurredAt:  e.now(),
		WorkspaceID: p.WorkspaceID,
		TaskID:      "imp:" + p.ID,
		RunID:       p.RunID,
		PrincipalID: principalID,
		Action:      action,
		Outcome:     outcome,
		ApprovalID:  approvalID,
	})
}

// TickInput carries the caller context for a scheduled or manual run.
type TickInput struct {
	WorkspaceID string
	FactoryID   string
	Trigger     string // "threshold" | "age" | "manual"
	Principal   auth.Principal
}

// Tick aggregates eligible workers and creates at most one proposal + one
// DispatchTask per worker. Calling Tick again while proposals are active is a
// no-op (partial unique index + active check).
func (e *Engine) Tick(ctx context.Context, in TickInput) ([]Proposal, []string, error) {
	if e.Store == nil || e.Resolve == nil {
		return nil, nil, errors.New("self_improvement.not_configured")
	}
	cfg, optIn, guidance, err := e.Resolve(ctx, in.FactoryID)
	if err != nil {
		return nil, nil, err
	}
	if !cfg.Enabled {
		return []Proposal{}, []string{}, nil
	}
	trigger := in.Trigger
	if trigger == "" {
		trigger = "threshold"
	}
	if trigger != "threshold" && trigger != "age" && trigger != "manual" {
		return nil, nil, fmt.Errorf("self_improvement.bad_request: unknown trigger %q", trigger)
	}
	now := e.now()
	// F20-F4: manual runs are rate limited and every trigger is subject to
	// the per-factory daily proposal cap and daily imp: budget cap.
	quota, qerr := e.loadQuotaState(ctx, in.FactoryID, trigger, now)
	if qerr != nil {
		return nil, nil, qerr
	}
	if trigger == "manual" {
		if qe := quota.manualRateError(); qe != nil {
			return nil, nil, qe
		}
	}
	if qe := quota.capacityError(); qe != nil {
		if trigger != "manual" {
			if e.Ledger != nil {
				_, _ = e.Ledger.Append(ctx, audit.Event{
					OccurredAt: now, WorkspaceID: in.WorkspaceID,
					TaskID: "fac:" + in.FactoryID, PrincipalID: in.Principal.ID,
					Action: "self_improvement.quota_skipped", Command: qe.Code, Outcome: "denied",
				})
			}
			return []Proposal{}, []string{}, nil
		}
		return nil, nil, qe
	}
	limit := MaxClaimedFailures
	buckets, err := e.Store.EligibleWorkers(ctx, EligibilityQuery{
		FactoryID:    in.FactoryID,
		OptInScorers: optIn,
		Threshold:    cfg.FailedRunThreshold,
		Age:          FailureAgeDays * 24 * time.Hour,
		Trigger:      trigger,
		ClaimLimit:   limit,
		Now:          now,
		Cooldown:     e.cooldown(),
	})
	if err != nil {
		return nil, nil, err
	}
	proposals := []Proposal{}
	runIDs := []string{}
	for _, b := range buckets {
		// F20-F4: enforce the daily cap per created proposal, not just once
		// before the loop, so many eligible workers cannot overshoot it.
		if qe := quota.capacityError(); qe != nil {
			if trigger == "manual" && len(proposals) == 0 {
				return nil, nil, qe
			}
			break
		}
		p, runID, err := e.createAndDispatch(ctx, in, cfg, optIn, guidance, b)
		if err != nil {
			// Per-worker failure must not abort other workers' proposals.
			continue
		}
		proposals = append(proposals, p)
		if p.ID != "" {
			quota.consumeProposal()
		}
		if runID != "" {
			runIDs = append(runIDs, runID)
		}
	}
	return proposals, runIDs, nil
}

func (e *Engine) createAndDispatch(ctx context.Context, in TickInput, cfg Config, optIn []string, guidance AgentGuidance, b WorkerBucket) (Proposal, string, error) {
	// Check active proposal first: never enqueue a duplicate follow-up run.
	if _, err := e.Store.ActiveProposal(ctx, in.FactoryID, b.WorkerSlug); err == nil {
		return Proposal{}, "", ErrActiveProposal
	}
	// F20-F4: no fresh imp: budget / proposal for this worker until the
	// 6h cooldown after rejected/expired/failed/cancelled has elapsed.
	if err := e.checkWorkerCooldown(ctx, in.FactoryID, b.WorkerSlug, e.now()); err != nil {
		return Proposal{}, "", err
	}
	claim, err := e.Store.ClaimFailures(ctx, in.FactoryID, b.WorkerSlug, optIn, MaxClaimedFailures)
	if err != nil {
		return Proposal{}, "", err
	}
	if len(claim) == 0 {
		return Proposal{}, "", nil
	}
	now := e.now()
	id := e.newID("imp_")
	p := Proposal{
		ID:                id,
		WorkspaceID:       in.WorkspaceID,
		FactoryID:         in.FactoryID,
		WorkerSlug:        WorkerKey(b.WorkerSlug),
		Target:            "definition",
		Mode:              cfg.Mode,
		Trigger:           b.Trigger,
		Status:            StatusQueued,
		Title:             fmt.Sprintf("Self-improvement for %s", WorkerKey(b.WorkerSlug)),
		FilesChanged:      []string{},
		HarnessComponents: []HarnessComponent{},
		FailureCount:      len(claim),
		ReviewerType:      cfg.ReviewerType,
		CreatedBy:         in.Principal.ID,
		CreatedAt:         now,
		UpdatedAt:         now,
	}
	p.RegressionSection = RenderRegressions(p.ID, claim)
	if err := e.Store.CreateProposal(ctx, p, claim); err != nil {
		return Proposal{}, "", err
	}
	e.appendAudit(ctx, p, "self_improvement.proposal_created", "ok", in.Principal.ID, "")

	runID, err := e.dispatch(ctx, p, cfg, optIn, guidance, claim, in.Principal.ID)
	if err != nil {
		p.Status = StatusFailed
		p.FailureReason = err.Error()
		p.UpdatedAt = e.now()
		_ = e.Store.UpdateProposal(ctx, p)
		e.appendAudit(ctx, p, "self_improvement.failed", "failed", in.Principal.ID, "")
		return p, "", err
	}
	return p, runID, nil
}

func (e *Engine) dispatch(ctx context.Context, p Proposal, cfg Config, optIn []string, guidance AgentGuidance, claim []Failure, principalID string) (string, error) {
	taskID := "imp:" + p.ID
	limitUSD := cfg.BudgetUSD
	if limitUSD <= 0 {
		limitUSD = cfg.FactoryBudgetUSD
	}
	if e.Budget != nil && limitUSD > 0 {
		e.Budget.SetLimit(taskID, budget.TenthsFromUSD(limitUSD))
		if e.Budget.Limit(taskID) <= 0 {
			return "", errors.New("budget_setup_failed")
		}
	}
	runID := e.newID("run_")
	ids := make([]string, 0, len(claim))
	for _, f := range claim {
		ids = append(ids, f.ScorerResultID)
	}
	workerName := p.WorkerSlug
	if workerName == "" || workerName == TaskWorkerKey {
		workerName = "self_improve"
	}
	// F20-F1: safe default envelope. Improvement runs always use the egress
	// broker boundary; the preparer below resolves the full F17 floor.
	prep := PrepareOutput{
		Engine:       guidance.Engine,
		Model:        guidance.Model,
		Profile:      guidance.Profile,
		Isolation:    "container",
		EgressBroker: true,
		RunnerLabels: append([]string{}, guidance.RunnerLabels...),
	}
	if prep.Engine == "" {
		prep.Engine = "claude"
	}
	if e.Prepare != nil {
		out, perr := e.Prepare.PrepareImprovement(ctx, PrepareInput{
			RunID:           runID,
			TaskID:          taskID,
			WorkspaceID:     p.WorkspaceID,
			PrincipalID:     principalID,
			FactoryID:       p.FactoryID,
			WorkerName:      workerName,
			Snapshot:        guidance.Snapshot,
			Engine:          guidance.Engine,
			Model:           guidance.Model,
			Profile:         guidance.Profile,
			RunnerLabels:    guidance.RunnerLabels,
			BudgetCapTenths: int64(budget.TenthsFromUSD(limitUSD)),
		})
		if perr != nil {
			return "", fmt.Errorf("prepare_failed: %w", perr)
		}
		if !out.EgressBroker {
			return "", errors.New("prepare_failed: security floor violation (egressBroker disabled)")
		}
		if strings.TrimSpace(out.WorkloadToken) == "" {
			return "", errors.New("prepare_failed: security floor violation (missing workload token)")
		}
		if strings.TrimSpace(out.Isolation) == "" {
			out.Isolation = "container"
		}
		prep = out
	}
	if !prep.EgressBroker {
		prep.EgressBroker = true
	}
	labels := append([]string{}, prep.RunnerLabels...)
	isoLabel := "isolation:" + prep.Isolation
	if !containsString(labels, isoLabel) {
		labels = append(labels, isoLabel)
	}
	task := queue.DispatchTask{
		WorkspaceID:        p.WorkspaceID,
		PrincipalID:        principalID,
		TaskID:             taskID,
		RunID:              runID,
		Lane:               "slow",
		Prompt:             RenderPrompt(p, claim, guidance),
		Engine:             prep.Engine,
		Model:              prep.Model,
		ReasoningLevel:     prep.ReasoningLevel,
		Profile:            prep.Profile,
		Isolation:          prep.Isolation,
		EgressBroker:       true,
		WorkloadToken:      prep.WorkloadToken,
		RunnerLabels:       labels,
		WorkerInvocationID: prep.WorkerInvocationID,
		Context: map[string]any{
			"kind":              ContextKind,
			"proposal_id":       p.ID,
			"factory_id":        p.FactoryID,
			"scorer_result_ids": ids,
			"opt_in_scorers":    optIn,
			"security_floor": map[string]any{
				"egress_broker": true,
				"isolation":     prep.Isolation,
				"profile":       prep.Profile,
			},
		},
	}
	if e.Enqueuer == nil {
		return "", errors.New("dispatch_failed: enqueuer not configured")
	}
	// Recorded before the run can start, so a fast result is not dropped. The
	// caller marks the proposal failed if the enqueue does not happen.
	p.Status = StatusRunning
	p.RunID = runID
	now := e.now()
	p.StartedAt = &now
	p.UpdatedAt = now
	if err := e.Store.UpdateProposal(ctx, p); err != nil {
		return "", err
	}
	if _, err := e.Enqueuer.Enqueue(ctx, task); err != nil {
		return "", fmt.Errorf("dispatch_failed: %w", err)
	}
	e.appendAudit(ctx, p, "self_improvement.run_dispatched", "ok", principalID, "")
	return runID, nil
}

func containsString(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}
