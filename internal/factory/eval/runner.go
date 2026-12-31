package eval

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/budget"
	"github.com/aegis/aegis/internal/factory/definition"
	"github.com/aegis/aegis/internal/queue"
)

// RunTerminalEvent is the normalized terminal run signal from F16/F17 (§5.1.1).
type RunTerminalEvent struct {
	WorkspaceID          string
	FactoryID            string
	DefinitionSnapshotID string
	WorkItemID           string
	WorkItemState        string
	StageRunID           string
	RunID                string
	Stage                string
	WorkerSlug           string
	State                string // completed|finished|failed|orphaned|cancelled
	TrialID              string // benchmark trials are scored by benchmark orchestrator
	OutputText           string
	OutputJSON           map[string]any
	ErrorCode            string
	ErrorMessage         string
}

// IsTerminalRunState matches budget.isTerminal and the §5.1.1 backstop set.
func IsTerminalRunState(state string) bool {
	switch strings.ToLower(state) {
	case "completed", "finished", "failed", "orphaned", "cancelled":
		return true
	default:
		return false
	}
}

// TranscriptSource resolves a run's output_text + output_json for judge prompts
// (F18 §5.2); implemented by the gateway's F16 stage_runs reader.
type TranscriptSource interface {
	Transcript(ctx context.Context, runID string) (string, map[string]any, error)
}

// RunContext is the verified run metadata resolved from F16 storage (F18-F3).
type RunContext struct {
	RunID       string
	WorkspaceID string
	FactoryID   string
	WorkItemID  string
	StageRunID  string
	Stage       string
	WorkerSlug  string
	State       string
	OutputText  string
	OutputJSON  map[string]any
	// Set by the Postgres resolver for automatic scoring.
	Kind                 string // stage | foreman_turn
	DefinitionSnapshotID string
	WorkItemState        string
	Source               string
}

// RunContextResolver binds a run_id to its owning factory/workspace and terminal state (F18-F3).
type RunContextResolver interface {
	ResolveRun(ctx context.Context, runID string) (RunContext, error)
}

// Config wires F18 to F15/F16/F17, budget, audit and Asynq.
type Config struct {
	Store              Store
	Definitions        DefinitionSource
	Budget             TaskBudget
	Ledger             AuditAppender
	Enqueuer           JobEnqueuer
	RunEnqueuer        queue.Enqueuer // single F16/F17 dispatch path (queue.Enqueue)
	Judge              JudgeCaller
	Transcripts        TranscriptSource     // F16 stage_runs.output_text / output_json reader
	RunContextResolver RunContextResolver   // F18-F3: binds manual rescore run_id -> factory/workspace
	TrialPreparer      TrialPreparer        // F18-F2: runs worker.Service.Prepare + applySecurityFloor
	PracticeClones     PracticeCloneManager // B8; default nil (off)
	TraceSource        TraceSource          // B7 promotion trace/commit source
	PageEvidence       PageEvidenceResolver // AG-19 revision-pinned workspace docpages resolver
	CancelHook         func(ctx context.Context, runID string) error
	Env                []string
	Now                func() time.Time
	Logger             *log.Logger
}

// Service is the F18 scoring + benchmark orchestrator. Scoring is strictly
// advisory: it never mutates WorkItem state, work_item_events, or "tsk_" budgets.
type Service struct {
	cfg           Config
	limitsMu      sync.Map // budgetTaskID -> struct{} ensures SetLimit first-writer-wins
	budgetBlocked sync.Map // budgetTaskID -> true after ErrBudgetExceeded (F18-F5)
	reservedByID  sync.Map // scorer_result_id -> int64 already reserved for this job
	transcripts   sync.Map // scorer_result_id -> encoded transcript (event payload)
	trialOutput   sync.Map // trial_id -> output text of the finished trial
}

func NewService(cfg Config) *Service {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Env == nil {
		cfg.Env = environ()
	}
	if cfg.Judge == nil {
		cfg.Judge = &HTTPJudgeCaller{}
	}
	return &Service{cfg: cfg}
}

// SetJudge replaces the configured JudgeCaller (used at startup to wrap
// HTTPJudgeCaller with Decision2JudgeCaller).
func (s *Service) SetJudge(j JudgeCaller) {
	if s != nil && j != nil {
		s.cfg.Judge = j
	}
}

func environ() []string { return os.Environ() }

func (s *Service) logf(format string, args ...any) {
	if s.cfg.Logger != nil {
		s.cfg.Logger.Printf("eval: "+format, args...)
	}
}

func (s *Service) audit(ctx context.Context, workspaceID, factoryID, taskID, action, outcome string) {
	if s.cfg.Ledger == nil {
		return
	}
	_, _ = s.cfg.Ledger.Append(ctx, audit.Event{
		OccurredAt:  s.cfg.Now().UTC(),
		WorkspaceID: workspaceID,
		TaskID:      taskID,
		Action:      action,
		Outcome:     outcome,
	})
}

// EnsureLimit guarantees a "scor:" budget limit exists before any judge call (D4/R24).
func (s *Service) EnsureLimit(budgetTaskID string, limitTenths int) {
	if s.cfg.Budget == nil || !strings.HasPrefix(budgetTaskID, "scor:") {
		return
	}
	if _, loaded := s.limitsMu.LoadOrStore(budgetTaskID, struct{}{}); loaded {
		return
	}
	if s.cfg.Budget.Limit(budgetTaskID) <= 0 {
		s.cfg.Budget.SetLimit(budgetTaskID, limitTenths)
	}
}

func (s *Service) compileSnapshot(ctx context.Context, fdefID string) (*CompiledDefinition, error) {
	if s.cfg.Definitions == nil {
		return nil, ErrEvalUnavailable
	}
	snap, err := s.cfg.Definitions.Snapshot(ctx, fdefID)
	if err != nil {
		return nil, err
	}
	if snap.ID == "" {
		snap.ID = fdefID
	}
	def, _ := ValidateSnapshotWithEnv(snap, definition.Options{Stored: true}, s.cfg.Env)
	if def == nil {
		return nil, ErrInvalidRequest
	}
	return def, nil
}

func (s *Service) enqueue(ctx context.Context, job EnqueueJob) error {
	if s.cfg.Enqueuer == nil {
		return nil
	}
	return s.cfg.Enqueuer.EnqueueEval(ctx, job)
}

func judgeJobPayload(id string) []byte {
	b, _ := marshalJSON(map[string]any{"scorer_result_id": id})
	return b
}

// OnRunTerminal is a non-blocking, error-swallowing terminal hook (§5.1).
// It only creates queued scorer_results and enqueues scorer:judge jobs.
func (s *Service) OnRunTerminal(ctx context.Context, ev RunTerminalEvent) error {
	if !IsTerminalRunState(ev.State) || ev.TrialID != "" || ev.DefinitionSnapshotID == "" || s.cfg.Store == nil {
		return nil
	}
	def, err := s.compileSnapshot(ctx, ev.DefinitionSnapshotID)
	if err != nil {
		s.logf("OnRunTerminal resolve snapshot %s: %v", ev.DefinitionSnapshotID, err)
		return nil // never propagate to consumer/hook
	}
	now := s.cfg.Now().UTC()
	for _, slug := range SortedSlugs(def.Scorers) {
		sc := def.Scorers[slug]
		if !sc.Enabled {
			continue
		}
		eligible, _, sKind, sID := scorerEligible(sc, ev)
		if !eligible {
			continue
		}
		subjectKind, subjectID := SubjectRun, ev.RunID
		if subjectID == "" {
			subjectID = ev.StageRunID
		}
		if sKind != "" {
			subjectKind, subjectID = sKind, sID
		}
		rate := sc.SamplingRate
		if sc.Evaluator == "deterministic" {
			rate = 100 // deterministic checks have zero LLM cost
		}
		if !Sampled(ev.FactoryID, slug, subjectID, rate) {
			continue
		}
		id, err := NewID("scor_")
		if err != nil {
			continue
		}
		budgetUSD, _ := ResolveBudgetUSD(sc, def, s.cfg.Env)
		budgetID := BudgetTaskID(ev.WorkItemID, ev.RunID, "")
		s.EnsureLimit(budgetID, usdToTenths(budgetUSD))
		row := ScorerResult{
			ID: id, WorkspaceID: ev.WorkspaceID, FactoryID: ev.FactoryID,
			DefinitionSnapshotID: ev.DefinitionSnapshotID, ScorerSlug: slug,
			ScorerName: sc.Name, ScorerSHA256: sc.SHA256,
			TargetKind: targetKindFor(sc), WorkerSlug: ev.WorkerSlug,
			Stage: ev.Stage, StageRunID: ev.StageRunID,
			WorkItemID: ev.WorkItemID, RunID: nullIfEmpty(ev.RunID),
			SubjectKind: subjectKind, SubjectID: subjectID,
			Status: ScorerQueued, BudgetTaskID: budgetID,
			Sampled: true, Trigger: TriggerAuto, IsCurrent: true,
			DedupeKey: AutoDedupeKey(ev.FactoryID, slug, subjectKind, subjectID, sc.SHA256, ev.DefinitionSnapshotID),
			CreatedAt: now,
		}
		created, inserted, err := s.cfg.Store.InsertScorerResult(ctx, row)
		if err != nil || !inserted {
			continue
		}
		s.storeTranscript(created.ID, ev.OutputText, ev.OutputJSON)
		_ = s.enqueue(ctx, EnqueueJob{
			Type: "scorer:judge", Queue: "eval", TaskID: created.ID,
			Payload: judgeJobPayload(created.ID), MaxRetry: MaxAttempts - 1,
		})
	}
	return nil
}

func targetKindFor(sc *CompiledScorer) string {
	if sc.ScopeMode != "" {
		return TargetTask
	}
	if len(sc.Workers) > 0 {
		return TargetWorker
	}
	return TargetStage
}

func scorerEligible(sc *CompiledScorer, ev RunTerminalEvent) (bool, string, string, string) {
	switch targetKindFor(sc) {
	case TargetWorker:
		for _, w := range sc.Workers {
			if w == ev.WorkerSlug {
				return true, TargetWorker, "", ""
			}
		}
	case TargetStage:
		for _, st := range sc.Stages {
			if st == ev.Stage {
				return true, TargetStage, "", ""
			}
		}
	case TargetTask:
		switch strings.ToLower(ev.WorkItemState) {
		case "done", "failed", "cancelled":
			return true, TargetTask, SubjectWorkItem, ev.WorkItemID
		}
	}
	return false, "", "", ""
}

// ManualInput triggers an on-demand scorer result (B4, §6.6).
type ManualInput struct {
	WorkspaceID          string
	FactoryID            string
	DefinitionSnapshotID string
	ScorerSlug           string
	RunID                string
	WorkItemID           string
	StageRunID           string
	Stage                string
	WorkerSlug           string
	State                string
	OutputText           string
	OutputJSON           map[string]any
	CreatedBy            string
}

// ManualResult creates a manual scorer result, bypassing sampling and superseding
// any current result for the same subject (§6.6). Judge unresolved → 422.
func (s *Service) ManualResult(ctx context.Context, in ManualInput) (ScorerResult, error) {
	if s.cfg.Store == nil {
		return ScorerResult{}, ErrEvalUnavailable
	}
	if s.cfg.RunContextResolver != nil {
		if strings.TrimSpace(in.RunID) == "" {
			return ScorerResult{}, ErrNotFound
		}
		rc, err := s.cfg.RunContextResolver.ResolveRun(ctx, in.RunID)
		if err != nil || rc.FactoryID != in.FactoryID || rc.WorkspaceID != in.WorkspaceID {
			return ScorerResult{}, ErrNotFound
		}
		in.WorkItemID = rc.WorkItemID
		in.StageRunID = rc.StageRunID
		in.Stage = rc.Stage
		in.WorkerSlug = rc.WorkerSlug
		in.State = rc.State
		if rc.OutputText != "" || len(rc.OutputJSON) > 0 {
			in.OutputText = rc.OutputText
			in.OutputJSON = rc.OutputJSON
		}
	}
	if !IsTerminalRunState(in.State) {
		return ScorerResult{}, ErrRunNotTerminal
	}
	def, err := s.compileSnapshot(ctx, in.DefinitionSnapshotID)
	if err != nil {
		return ScorerResult{}, err
	}
	sc, ok := def.Scorers[in.ScorerSlug]
	if !ok {
		return ScorerResult{}, ErrNotFound
	}
	if !sc.Enabled {
		return ScorerResult{}, ErrJudgeUnresolved
	}
	id, err := NewID("scor_")
	if err != nil {
		return ScorerResult{}, err
	}
	now := s.cfg.Now().UTC()
	kind := targetKindFor(sc)
	subjectKind, subjectID := SubjectRun, in.RunID
	if kind == TargetTask {
		subjectKind, subjectID = SubjectWorkItem, in.WorkItemID
	}
	budgetUSD, _ := ResolveBudgetUSD(sc, def, s.cfg.Env)
	budgetID := BudgetTaskID(in.WorkItemID, in.RunID, "")
	s.EnsureLimit(budgetID, usdToTenths(budgetUSD))
	row := ScorerResult{
		ID: id, WorkspaceID: in.WorkspaceID, FactoryID: in.FactoryID,
		DefinitionSnapshotID: in.DefinitionSnapshotID, ScorerSlug: in.ScorerSlug,
		ScorerName: sc.Name, ScorerSHA256: sc.SHA256, TargetKind: kind,
		WorkerSlug: in.WorkerSlug, Stage: in.Stage, StageRunID: in.StageRunID,
		WorkItemID: in.WorkItemID, RunID: nullIfEmpty(in.RunID),
		SubjectKind: subjectKind, SubjectID: subjectID,
		Status: ScorerQueued, BudgetTaskID: budgetID,
		Sampled: false, Trigger: TriggerManual, IsCurrent: true,
		DedupeKey: "manual|" + id, CreatedAt: now,
	}
	created, _, err := s.cfg.Store.InsertScorerResult(ctx, row)
	if err != nil {
		return ScorerResult{}, err
	}
	if err := s.cfg.Store.SupersedeCurrent(ctx, created); err != nil {
		return ScorerResult{}, err
	}
	s.storeTranscript(created.ID, in.OutputText, in.OutputJSON)
	_ = s.enqueue(ctx, EnqueueJob{
		Type: "scorer:judge", Queue: "eval", TaskID: created.ID,
		Payload: judgeJobPayload(created.ID), MaxRetry: MaxAttempts - 1,
	})
	return created, nil
}

// RetryableError signals Asynq to redeliver the judge job (§5.2).
type RetryableError struct {
	Code string
	Err  error
}

func (e *RetryableError) Error() string { return e.Code }
func (e *RetryableError) Unwrap() error { return e.Err }

// ClaimAndEvaluate claims one judge job and makes at most one provider call.
// Returns (terminal=true, nil) when the row reached succeeded/unknown;
// returns (false, *RetryableError) when Asynq should retry without finalizing.
func (s *Service) ClaimAndEvaluate(ctx context.Context, id string) (bool, error) {
	if s.cfg.Store == nil {
		return false, ErrEvalUnavailable
	}
	claimed, err := s.cfg.Store.ClaimScorerResult(ctx, id, MaxAttempts, 5*time.Minute, s.cfg.Now())
	if err != nil {
		return false, err
	}
	if claimed == nil {
		return true, nil // idempotent redelivery / terminal row
	}
	def, err := s.compileSnapshot(ctx, claimed.DefinitionSnapshotID)
	if err != nil {
		return s.finishUnknown(ctx, *claimed, ErrCodeJudgeRouteUnavailable, err.Error()), nil
	}
	sc, ok := def.Scorers[claimed.ScorerSlug]
	if claimed.ScorerSlug == CorrectnessScorer {
		sc, ok = s.correctnessScorer(ctx, def, *claimed)
	}
	if !ok || sc.SHA256 != claimed.ScorerSHA256 {
		return s.finishUnknown(ctx, *claimed, ErrCodeJudgeRouteUnavailable, "scorer snapshot mismatch"), nil
	}
	// B5/R24: set "scor:" limit before any judge call; safety margin 10 tenths.
	budgetUSD, _ := ResolveBudgetUSD(sc, def, s.cfg.Env)
	budgetID := claimed.BudgetTaskID
	if budgetID == "" || !strings.HasPrefix(budgetID, "scor:") {
		budgetID = BudgetTaskID(claimed.WorkItemID, claimed.RunID, claimed.TrialID)
		claimed.BudgetTaskID = budgetID
	}
	s.EnsureLimit(budgetID, usdToTenths(budgetUSD))
	if _, blocked := s.budgetBlocked.Load(budgetID); blocked {
		claimed.BudgetError = "exceeded"
		return s.finishUnknown(ctx, *claimed, ErrCodeBudgetExceeded, "budget_error: prior call exceeded budget"), nil
	}
	// B6: deterministic evaluator (0 token, 0 cost, no provider call).
	if sc.Evaluator == "deterministic" {
		return s.finishDeterministic(ctx, *claimed, sc), nil
	}
	var prompt JudgePrompt
	if sc.Evaluator == "groundedness" {
		gcfg := GroundednessConfig{RequireEvidence: true, MaxEvidenceChars: DefaultMaxEvidenceChars}
		if sc.Groundedness != nil {
			gcfg = *sc.Groundedness
		}
		transcript := s.loadTranscript(ctx, claimed.ID, claimed.RunID)
		var outJSON map[string]any
		if s.cfg.Transcripts != nil && claimed.RunID != "" {
			if _, oj, err := s.cfg.Transcripts.Transcript(ctx, claimed.RunID); err == nil && len(oj) > 0 {
				outJSON = oj
			}
		}
		if len(outJSON) == 0 && strings.HasPrefix(strings.TrimSpace(transcript), "{") {
			var parsed map[string]any
			if json.Unmarshal([]byte(transcript), &parsed) == nil {
				outJSON = parsed
			}
		}
		pre := PrecheckGroundedness(ctx, claimed.WorkspaceID, gcfg, transcript, outJSON, s.cfg.PageEvidence)
		if !pre.Passed {
			failLabel := bestLabel(sc, false)
			passed := false
			score := failLabel.Score
			now := s.cfg.Now().UTC()
			claimed.Status = ScorerSucceeded
			claimed.Classification = failLabel.Value
			claimed.Score = &score
			claimed.Passed = &passed
			claimed.Reasoning = "[groundedness] " + pre.Reason
			claimed.InputTokens, claimed.OutputTokens, claimed.CostTenths = 0, 0, 0
			claimed.JudgeProvider, claimed.JudgeModel, claimed.JudgeRoute = "groundedness-precheck", "", ""
			claimed.ErrorCode, claimed.ErrorMessage, claimed.LeaseExpiresAt = "", "", nil
			claimed.CompletedAt = &now
			_ = s.cfg.Store.SaveScorerResult(ctx, *claimed)
			s.audit(ctx, claimed.WorkspaceID, claimed.FactoryID, budgetID, "scorer.evaluated", failLabel.Value)
			return true, nil
		}
		prompt = BuildGroundednessPrompt(sc, gcfg, transcript, pre)
	} else {
		prompt = BuildJudgePrompt(sc, s.loadTranscript(ctx, claimed.ID, claimed.RunID))
	}
	spec, ok, code := ResolveJudge(sc, def, s.cfg.Env)
	if !ok {
		return s.finishUnknown(ctx, *claimed, code, "judge route unavailable"), nil
	}
	// F18-F5: reserve atomically BEFORE calling Judge.Call to prevent TOCTOU overspend.
	// Track already-reserved amount per scorer_result_id so retries do not double-charge.
	reserved := int64(0)
	if s.cfg.Budget != nil {
		if prev, ok := s.reservedByID.Load(claimed.ID); ok {
			reserved = prev.(int64)
		} else {
			if s.cfg.Budget.Spent(budgetID)+BudgetSafetyTenths > s.cfg.Budget.Limit(budgetID) {
				s.budgetBlocked.Store(budgetID, true)
				claimed.BudgetError = "exceeded"
				return s.finishUnknown(ctx, *claimed, ErrCodeBudgetExceeded, "budget_error: judge budget exhausted before call"), nil
			}
			reserved = worstCaseJudgeCostTenths(prompt, spec)
			if rerr := s.cfg.Budget.TryCharge(ctx, budgetID, int(reserved)); errors.Is(rerr, budget.ErrBudgetExceeded) {
				s.budgetBlocked.Store(budgetID, true)
				claimed.BudgetError = "exceeded"
				s.audit(ctx, claimed.WorkspaceID, claimed.FactoryID, budgetID, "scorer.budget_exceeded", "exceeded")
				return s.finishUnknown(ctx, *claimed, ErrCodeBudgetExceeded, "budget_error: reserve exceeded budget"), nil
			} else if rerr != nil {
				claimed.BudgetError = "exceeded"
				return s.finishUnknown(ctx, *claimed, ErrCodeBudgetExceeded, "budget_error: "+rerr.Error()), nil
			}
			s.reservedByID.Store(claimed.ID, reserved)
		}
	}
	callOut, callErr := s.cfg.Judge.Call(ctx, spec, prompt)
	if callErr != nil {
		errCode, retryable := ClassifyJudgeError(callErr)
		if retryable && claimed.Attempt < MaxAttempts {
			s.releaseLease(ctx, claimed)
			return false, &RetryableError{Code: errCode, Err: callErr}
		}
		return s.finishUnknown(ctx, *claimed, errCode, callErr.Error()), nil
	}
	out, err := ValidateJudgeOutput(callOut.RawContent, sc)
	if err != nil {
		if claimed.Attempt < MaxAttempts {
			s.releaseLease(ctx, claimed)
			return false, &RetryableError{Code: ErrCodeJudgeInvalidOutput, Err: err}
		}
		return s.finishUnknown(ctx, *claimed, ErrCodeJudgeInvalidOutput, "judge returned undeclared label or invalid JSON"), nil
	}
	if prompt.Truncated && !strings.HasPrefix(out.Reasoning, "[truncated] ") {
		out.Reasoning = "[truncated] " + out.Reasoning
	}
	inp, outp := callOut.InputTokens, callOut.OutputTokens
	if inp == 0 && outp == 0 {
		inp = len(prompt.System+prompt.User) / 4
		outp = len(out.Reasoning) / 4
		if inp+outp == 0 {
			outp = 1
		}
		out.EstimatedCost = true
	}
	cost := CostTenths(inp, outp, spec)
	if s.cfg.Budget != nil && cost > reserved {
		if cerr := s.cfg.Budget.TryCharge(ctx, budgetID, int(cost-reserved)); errors.Is(cerr, budget.ErrBudgetExceeded) {
			s.budgetBlocked.Store(budgetID, true)
			claimed.BudgetError = "exceeded"
			claimed.InputTokens, claimed.OutputTokens, claimed.CostTenths = inp, outp, cost
			claimed.JudgeProvider, claimed.JudgeModel, claimed.JudgeRoute = spec.Provider, spec.Model, spec.Route
			s.audit(ctx, claimed.WorkspaceID, claimed.FactoryID, budgetID, "scorer.budget_exceeded", "exceeded")
			return s.finishUnknown(ctx, *claimed, ErrCodeBudgetExceeded, "budget_error: exceeded after call"), nil
		}
	}
	if reserved > cost {
		// Record the full reserved charge so scorer_results.cost_tenths stays
		// consistent with task_budget.spent until a refund seam is added (F18-F5).
		cost = reserved
	}
	label := sc.LabelByValue[out.Classification]
	passed := label.Score >= sc.PassingScore
	now := s.cfg.Now().UTC()
	claimed.Status = ScorerSucceeded
	claimed.Classification = out.Classification
	score := label.Score
	claimed.Score = &score
	claimed.Passed = &passed
	claimed.Reasoning = out.Reasoning
	claimed.JudgeProvider, claimed.JudgeModel, claimed.JudgeRoute = spec.Provider, spec.Model, spec.Route
	claimed.InputTokens, claimed.OutputTokens, claimed.CostTenths = inp, outp, cost
	claimed.ErrorCode, claimed.ErrorMessage, claimed.LeaseExpiresAt = "", "", nil
	claimed.CompletedAt = &now
	if err := s.cfg.Store.SaveScorerResult(ctx, *claimed); err != nil {
		return false, err
	}
	s.audit(ctx, claimed.WorkspaceID, claimed.FactoryID, budgetID, "scorer.evaluated", out.Classification)
	return true, nil
}

func worstCaseJudgeCostTenths(prompt JudgePrompt, spec JudgeSpec) int64 {
	inTok := len(prompt.System+prompt.User)/4 + 1
	outTok := spec.MaxOutputTokens
	if outTok <= 0 {
		outTok = 512
	}
	c := CostTenths(inTok, outTok, spec)
	if c < 1 && (spec.InputUSDPerMTok > 0 || spec.OutputUSDPerMTok > 0) {
		c = 1
	}
	return c
}

func (s *Service) finishDeterministic(ctx context.Context, r ScorerResult, sc *CompiledScorer) bool {
	ev := EvalEvidence{Transcript: s.loadTranscript(ctx, r.ID, r.RunID)}
	if ev.Transcript == "" {
		ev.Transcript = r.Reasoning
	}
	// Deterministic scorer inputs can also be attached as JSON via SetEvidence.
	var inputs struct {
		Transcript string            `json:"transcript"`
		Artifacts  map[string]string `json:"artifacts"`
		ExitCode   *int              `json:"exit_code"`
		JSON       map[string]any    `json:"json"`
	}
	if strings.HasPrefix(r.Reasoning, "{") && marshalUnmarshal(r.Reasoning, &inputs) == nil {
		ev = EvalEvidence(inputs)
	}
	if ev.JSON == nil && s.cfg.Transcripts != nil && r.RunID != "" {
		if _, outJSON, err := s.cfg.Transcripts.Transcript(ctx, r.RunID); err == nil && len(outJSON) > 0 {
			ev.JSON = outJSON
		}
	}
	res, err := EvaluateDeterministic(sc, ev)
	now := s.cfg.Now().UTC()
	if err != nil {
		return s.finishUnknown(ctx, r, ErrCodeJudgeInvalidOutput, err.Error())
	}
	r.Status = ScorerSucceeded
	r.Classification = res.Classification
	r.Score = &res.Score
	r.Passed = &res.Passed
	r.Reasoning = res.Reasoning
	r.InputTokens, r.OutputTokens, r.CostTenths = 0, 0, 0
	r.JudgeProvider, r.JudgeModel, r.JudgeRoute = "deterministic", "", ""
	r.ErrorCode, r.ErrorMessage, r.LeaseExpiresAt = "", "", nil
	r.CompletedAt = &now
	_ = s.cfg.Store.SaveScorerResult(ctx, r)
	s.audit(ctx, r.WorkspaceID, r.FactoryID, r.BudgetTaskID, "scorer.evaluated", res.Classification)
	return true
}

func (s *Service) releaseLease(ctx context.Context, r *ScorerResult) {
	past := s.cfg.Now().Add(-time.Second)
	r.LeaseExpiresAt = &past
	_ = s.cfg.Store.SaveScorerResult(ctx, *r)
}

func (s *Service) finishUnknown(ctx context.Context, r ScorerResult, code, message string) bool {
	now := s.cfg.Now().UTC()
	r.Status = ScorerUnknown
	r.Classification, r.Score, r.Passed = "", nil, nil
	r.ErrorCode, r.ErrorMessage = code, message
	r.LeaseExpiresAt = nil
	r.CompletedAt = &now
	_ = s.cfg.Store.SaveScorerResult(ctx, r)
	s.audit(ctx, r.WorkspaceID, r.FactoryID, r.BudgetTaskID, "scorer.evaluated", code)
	return true
}

// RunJudge processes one scorer:judge job through all allowed attempts.
// Used by the Asynq handler / integration harness; ClaimAndEvaluate exposes the
// single-attempt retryable seam.
func (s *Service) RunJudge(ctx context.Context, id string) error {
	for i := 0; i < MaxAttempts; i++ {
		terminal, err := s.ClaimAndEvaluate(ctx, id)
		if terminal || err == nil {
			return nil
		}
		var re *RetryableError
		if !errors.As(err, &re) {
			return err
		}
	}
	return nil
}

// Tick implements the eval:tick backstop (§5.1.6): re-enqueue stale leases.
func (s *Service) Tick(ctx context.Context) error {
	if s.cfg.Store == nil {
		return nil
	}
	stale, err := s.cfg.Store.StaleScorerResults(ctx, s.cfg.Now().Add(-5*time.Minute), 200)
	if err != nil {
		return err
	}
	for _, r := range stale {
		_ = s.enqueue(ctx, EnqueueJob{
			Type: "scorer:judge", Queue: "eval", TaskID: r.ID,
			Payload: judgeJobPayload(r.ID), MaxRetry: MaxAttempts - 1,
		})
	}
	_, _ = s.ReconcilePracticeClones(ctx, time.Hour)
	return nil
}

// SetEvidence attaches structured deterministic evidence to a queued row's
// reasoning field (used by the benchmark/scoring orchestrator before RunJudge).
func (s *Service) storeTranscript(id, text string, outputJSON map[string]any) {
	if text == "" && len(outputJSON) == 0 {
		return
	}
	parts := []string{text}
	if len(outputJSON) > 0 {
		if b, err := marshalJSON(outputJSON); err == nil {
			parts = append(parts, string(b))
		}
	}
	s.transcripts.Store(id, strings.Join(parts, "\n"))
}

func (s *Service) loadTranscript(ctx context.Context, id, runID string) string {
	if v, ok := s.transcripts.Load(id); ok {
		if str, ok := v.(string); ok {
			return str
		}
	}
	if s.cfg.Transcripts != nil && runID != "" {
		text, obj, err := s.cfg.Transcripts.Transcript(ctx, runID)
		if err == nil {
			if len(obj) > 0 {
				if b, merr := marshalJSON(obj); merr == nil {
					text += "\n" + string(b)
				}
			}
			return text
		}
	}
	return ""
}

func (s *Service) SetEvidence(ctx context.Context, id string, ev EvalEvidence) error {
	r, err := s.cfg.Store.GetScorerResult(ctx, id)
	if err != nil {
		return err
	}
	b, err := marshalJSON(ev)
	if err != nil {
		return err
	}
	r.Reasoning = string(b)
	return s.cfg.Store.SaveScorerResult(ctx, r)
}

func nullIfEmpty(s string) string { return s }

// usdToTenths converts USD to tenths of cents (1 USD = 1000 tenths), rounding up.
func usdToTenths(usd float64) int {
	return int(usdTenths(usd))
}

func usdTenths(usd float64) int64 {
	if usd <= 0 {
		return 0
	}
	return int64(mathCeil(usd * 1000))
}

func mathCeil(f float64) float64 {
	i := int64(f)
	if float64(i) < f {
		return float64(i + 1)
	}
	return f
}

func marshalJSON(v any) ([]byte, error)        { return json.Marshal(v) }
func marshalUnmarshal(s string, dst any) error { return json.Unmarshal([]byte(s), dst) }
