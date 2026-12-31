package workitem

import (
	"context"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/aegis/aegis/internal/capability"
	"github.com/aegis/aegis/internal/factory/blueprint"
	"github.com/aegis/aegis/internal/factory/definition"
)

const (
	gateActionSkip = "gate_skip"
)

type txBeginner interface {
	BeginTx(ctx context.Context) (pgx.Tx, error)
}

// withWorkItemTx runs fn inside a Postgres transaction when the backing store
// supports transactions and ctx is not already inside one, making Store.Lock
// (SELECT ... FOR NO KEY UPDATE) hold an actual cross-goroutine / cross-replica
// row lock across read-decide-write transitions.
func (s *Service) withWorkItemTx(ctx context.Context, fn func(context.Context) error) error {
	if _, inTx := TxFromContext(ctx); inTx {
		return fn(ctx)
	}
	var sends sendQueue
	// An agent is told to start even if the request that caused it is gone.
	outside := context.WithoutCancel(ctx)
	ctx, owner := withAfterCommit(ctx, &sends)
	run := func() {
		if owner {
			for _, send := range sends {
				send(outside)
			}
		}
	}
	b, ok := s.cfg.Store.(txBeginner)
	if !ok {
		err := fn(ctx)
		run()
		return err
	}
	tx, err := b.BeginTx(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := fn(WithTx(ctx, tx)); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	run()
	return nil
}

func (s *Service) svcHasStageEvent(ctx context.Context, wiID, stageRunID, eventType string) bool {
	if stageRunID == "" {
		return false
	}
	events, _, err := s.cfg.Store.ListEvents(ctx, wiID, 0, 500, eventType)
	if err != nil {
		return false
	}
	for _, ev := range events {
		if ev.StageRunID == stageRunID {
			return true
		}
	}
	return false
}

// advance is the single durable driver entry point (F16-D1): locks the work
// item row inside a transaction, derives the next step from persisted state,
// and returns.
func (s *Service) advance(ctx context.Context, id string) error {
	return s.withWorkItemTx(ctx, func(ctx context.Context) error {
		wi, err := s.cfg.Store.Lock(ctx, id)
		if err != nil {
			return err
		}
		switch wi.State {
		case StateDone, StateCancelled, StateFailed, StateBlocked, StateAwaitingHuman:
			return nil
		}
		pending := svcPending(wi)
		if pending != nil && pending.NextLook != nil && pending.NextLook.After(s.cfg.Now()) {
			return nil
		}
		compiled, snap, err := s.svcCompile(ctx, wi)
		if err != nil {
			return err
		}
		if pending != nil {
			return s.svcResumePending(ctx, &wi, *pending, compiled, snap)
		}
		switch wi.State {
		case StateQueued:
			return s.svcEntry(ctx, &wi, compiled, snap, "system")
		case StateAwaitingGate:
			// Poll pending gate approvals without re-entering svcHandleTerminalRun
			// on the already-completed stage run referenced by ActiveStageRunID.
			return s.svcPollPendingGates(ctx, &wi, compiled, snap)
		case StateRunning:
			if wi.ActiveStageRunID != "" {
				sr, err := s.cfg.Store.GetStageRun(ctx, wi.ActiveStageRunID)
				if err != nil {
					return err
				}
				if sr.State == "queued" && s.cfg.Now().Sub(sr.CreatedAt) > dispatchGrace {
					// Committed but never marked sent: the gateway stopped in
					// between. Cancel in case the agent did get it, then retry.
					return s.svcAbandonRun(ctx, &wi, sr, compiled, snap, errDispatchLost)
				}
				if sr.State == "queued" || sr.State == "running" {
					if sr.Purpose == PurposeTournament {
						return s.svcAdvanceTournament(ctx, &wi, sr, compiled, snap)
					}
					if sr.StartedAt != nil && s.cfg.Now().Sub(*sr.StartedAt) > s.cfg.StageTimeout {
						return svcStageTimeoutBlock(ctx, s, &wi, sr, errStageTimeout, "system")
					}
					return nil
				}
				// Keep ActiveStageRunID pointing at the terminal run while evaluating
				// gates/transitions (§5.4); svcHandleTerminalRun is idempotent so
				// resuming after a gate decision never duplicates stage.completed.
				return s.svcHandleTerminalRun(ctx, &wi, sr, compiled, snap)
			}
			sr, err := s.cfg.Store.ActiveStageRun(ctx, wi.ID)
			if err != nil || sr == nil {
				last := &StageRun{WorkItemID: wi.ID, Stage: wi.CurrentStage, Kind: KindStage}
				return s.svcAfterStage(ctx, &wi, last, compiled, snap, "system")
			}
			return nil
		default:
			return nil
		}
	})
}

func (s *Service) svcEntry(ctx context.Context, wi *WorkItem, c *blueprint.Compiled, snap definition.Snapshot, actorID string) error {
	sc := svcScope(c, *wi)
	// start_stage picks the root entry only; a group keeps its own start.
	if startStage, ok := wi.SourceRef["start_stage"].(string); ok && startStage != "" && len(wi.CurrentScope) == 0 {
		return s.svcEnterTarget(ctx, wi, c, snap, startStage, "system", actorID)
	}
	if len(sc.Start) == 1 && sc.Start[0].When == "" {
		ev, err := s.svcEvidence(ctx, wi, EvidenceEntry, MethodDeterministic, "", sc.Start, map[string]any{"to": sc.Start[0].Target}, "single start edge", nil, "", "", "")
		if err != nil {
			return err
		}
		return s.svcEnterTarget(ctx, wi, c, snap, sc.Start[0].Target, ev.ID, actorID)
	}
	if handled, err := s.svcTryDecision2Entry(ctx, wi, c, snap, sc.Start, actorID); handled {
		return err
	}
	if err := s.svcDispatchForeman(ctx, wi, snap, "entry", sc.Worker, PurposeEntry, sc.Start, "", "", actorID, 1); err != nil {
		return err
	}
	return nil
}

// svcEnterTarget handles "end", inline nested groups and leaf stages.
func (s *Service) svcEnterTarget(ctx context.Context, wi *WorkItem, c *blueprint.Compiled, snap definition.Snapshot, target, decisionID, actorID string) error {
	if target == "end" {
		if len(wi.CurrentScope) > 0 {
			return s.svcPopScope(ctx, wi, c, snap, decisionID, actorID)
		}
		return s.svcFinish(ctx, wi, c, snap, decisionID, actorID)
	}
	st, ok := svcScope(c, *wi).Stages[target]
	if !ok {
		return fmt.Errorf("%w: stage %q", ErrUnknownStage, target)
	}
	if st.IsGroup && st.Scope != nil {
		wi.CurrentScope = append(wi.CurrentScope, ScopeFrame{Group: st.Name, Worker: st.Worker})
		wi.CurrentStage = st.Name
		if err := s.cfg.Store.Save(ctx, *wi); err != nil {
			return err
		}
		if _, err := s.svcAppendEvent(ctx, wi.ID, "work_item.transition", "system", actorID, "", "", decisionID, map[string]any{
			"from_state": wi.State, "to_state": wi.State, "reason": "enter_scope", "stage": st.Name, "decision_id": decisionID,
		}); err != nil {
			return err
		}
		return s.svcEntry(ctx, wi, c, snap, actorID)
	}
	return s.svcRunStage(ctx, wi, st, snap, decisionID, actorID, 1)
}

// svcRunStage dispatches one leaf stage.
func (s *Service) svcRunStage(ctx context.Context, wi *WorkItem, st blueprint.StageSpec, snap definition.Snapshot, decisionID, actorID string, attempt int) error {
	// F15-Δ1 / F19-Δ5: defer new stage dispatches when the factory is paused,
	// outside its shiftWindow, or over its daily limit. Running stages finish.
	// The tick comes back to the item, so it is told only once.
	if stopped, err := s.svcStopBlocked(ctx, wi, st.Name, decisionID, actorID); stopped || err != nil {
		return err
	}
	hold := map[string]any(nil)
	if s.cfg.Factory != nil {
		if fac, ferr := s.cfg.Factory.GetFactory(ctx, wi.FactoryID); ferr == nil && fac.Paused {
			hold = map[string]any{"reason": "factory_paused", "pause_reason": fac.PauseReason}
		}
	}
	if win := ParseShiftWindow(snap); hold == nil && win.Enabled && !win.IsDispatchOpen(s.cfg.Now()) {
		hold = map[string]any{"reason": "outside_shift_window", "dispatch_start": win.DispatchStart, "dispatch_cutoff": win.DispatchCutoff, "timezone": win.Timezone}
	}
	if hold == nil && s.cfg.Hold != nil {
		if why := s.cfg.Hold(ctx, wi.FactoryID); why != "" {
			hold = map[string]any{"reason": "daily_limit", "detail": why}
		}
	}
	later := pendingDispatch{Stage: st.Name, DecisionID: decisionID, Attempt: attempt}
	if hold == nil {
		var err error
		if hold, err = s.svcEngineHold(ctx, *wi, snap, st, &later); err != nil {
			return err
		}
	}
	if hold != nil {
		return s.svcDefer(ctx, wi, later, hold, actorID)
	}
	svcClearPending(wi)
	wi.CurrentStage = st.Name
	if err := s.cfg.Store.Save(ctx, *wi); err != nil {
		return err
	}
	reason, err := s.svcCheckBudget(ctx, *wi, snap)
	if err != nil {
		return err
	}
	if reason != "" {
		return s.svcTransition(ctx, wi, "", StateBlocked, reason, st.Name, decisionID, "system", actorID, nil)
	}
	entries, err := s.svcStageEntries(ctx, wi.ID, st.Name)
	if err != nil {
		return err
	}
	limit := maxStageEntries
	if st.MaxEntries > 0 && st.MaxEntries < limit {
		limit = st.MaxEntries
	}
	if entries >= limit {
		return s.svcTransition(ctx, wi, "", StateBlocked, "stage_entry_limit", st.Name, decisionID, "system", actorID, nil)
	}
	if n := ShouldRunTournament(st, *wi); n > 1 {
		return s.svcStartTournament(ctx, wi, st, snap, decisionID, actorID, attempt, n)
	}
	_, failReason, err := s.svcDispatch(ctx, wi, snap, st.Name, st, KindStage, "", st.Worker, "", actorID, attempt)
	if err != nil {
		if failReason == "dispatch_failed" {
			log.Printf("workitem: dispatch_failed wi=%s stage=%s worker=%s: %v", wi.ID, st.Name, st.Worker, err)
			return s.svcTransition(ctx, wi, "", StateBlocked, "dispatch_failed", st.Name, decisionID, "system", actorID, map[string]any{"error": err.Error()})
		}
		return err
	}
	return nil
}

func (s *Service) svcPopScope(ctx context.Context, wi *WorkItem, c *blueprint.Compiled, snap definition.Snapshot, decisionID, actorID string) error {
	frame := wi.CurrentScope[len(wi.CurrentScope)-1]
	wi.CurrentScope = wi.CurrentScope[:len(wi.CurrentScope)-1]
	group, ok := svcScope(c, *wi).Stages[frame.Group]
	if !ok {
		return fmt.Errorf("%w: scope group %q", ErrBlueprintInvalid, frame.Group)
	}
	wi.CurrentStage = frame.Group
	if err := s.cfg.Store.Save(ctx, *wi); err != nil {
		return err
	}
	if len(group.Gates) > 0 {
		sr, err := s.svcRecordGroupRun(ctx, wi, frame)
		if err != nil {
			return err
		}
		return s.svcHandleTerminalRun(ctx, wi, sr, c, snap)
	}
	return s.svcAfterStage(ctx, wi, &StageRun{Stage: frame.Group, Kind: KindStage, Worker: frame.Worker}, c, snap, actorID)
}

// purposeGroupReview marks the record a finished group's gates are decided on.
// No agent runs for it.
const purposeGroupReview = "group_review"

// svcRecordGroupRun stores a finished group as a completed stage run carrying
// the output of its last stage, so its gates open and resume like any other.
func (s *Service) svcRecordGroupRun(ctx context.Context, wi *WorkItem, frame ScopeFrame) (StageRun, error) {
	runs, err := s.cfg.Store.ListStageRuns(ctx, wi.ID)
	if err != nil {
		return StageRun{}, err
	}
	now := s.cfg.Now().UTC()
	sr := StageRun{
		WorkItemID: wi.ID, Stage: frame.Group, Kind: KindStage, Purpose: purposeGroupReview,
		Worker: frame.Worker, Attempt: 1, TaskID: wi.BudgetTaskID, State: "completed",
		StartedAt: &now, EndedAt: &now, CreatedAt: now,
	}
	if sr.Worker == "" {
		sr.Worker = "foreman"
	}
	for _, r := range runs {
		if r.Kind != KindStage || r.Purpose == PurposeTournamentAttempt {
			continue // the tournament itself has the output of its winner
		}
		if r.Stage == frame.Group && r.Purpose == purposeGroupReview {
			sr.Attempt = r.Attempt + 1
		} else if r.State == "completed" {
			sr.OutputJSON = r.OutputJSON
		}
	}
	if sr.ID, err = NewStageRunID(); err != nil {
		return StageRun{}, err
	}
	if sr.RunID, err = NewRunID(); err != nil {
		return StageRun{}, err
	}
	if err := s.cfg.Store.CreateStageRun(ctx, sr); err != nil {
		return StageRun{}, err
	}
	wi.ActiveStageRunID = sr.ID
	return sr, s.cfg.Store.Save(ctx, *wi)
}

func (s *Service) svcHandleTerminalRun(ctx context.Context, wi *WorkItem, sr StageRun, c *blueprint.Compiled, snap definition.Snapshot) error {
	if sr.State != "completed" {
		// The queue drops a run whose account ended while it waited for a node.
		active := wi.ActiveStageRunID
		wi.ActiveStageRunID = ""
		if stopped, err := s.svcStopBlocked(ctx, wi, sr.Stage, "", "system:foreman"); stopped || err != nil {
			return err
		}
		wi.ActiveStageRunID = active
	}
	if sr.State != "completed" && sr.ErrorCode == errEnqueueFailed {
		wi.ActiveStageRunID = ""
		return s.svcTransition(ctx, wi, "", StateBlocked, "dispatch_failed", sr.Stage, "", "system", "system:foreman", map[string]any{"error": sr.ErrorMessage})
	}
	if sr.State != "completed" && sr.ErrorCode == ErrProviderQuota && s.cfg.Quota != nil {
		return s.svcWaitForQuota(ctx, wi, sr, c, snap)
	}
	if sr.Kind == KindForemanTurn {
		return s.svcHandleForemanTerminal(ctx, wi, sr, c, snap)
	}
	if sr.ErrorCode == errNeedsInput {
		return s.svcHandleQuestion(ctx, wi, sr, c, snap)
	}
	if sr.State != "completed" {
		wi.ActiveStageRunID = ""
		if !s.svcHasStageEvent(ctx, wi.ID, sr.ID, "stage.failed") {
			_, _ = s.svcAppendEvent(ctx, wi.ID, "stage.failed", "foreman", "system:foreman", sr.ID, "", "", map[string]any{
				"stage_run_id": sr.ID, "run_id": sr.RunID, "error_code": sr.ErrorCode, "error_message": sr.ErrorMessage,
			})
			s.svcAudit(ctx, *wi, "system:foreman", "stage.failed", sr.RunID, "failed", sr.ErrorCode)
		}
		brake, err := s.svcEvaluateLoopBrake(ctx, *wi, sr)
		if err != nil {
			return err
		}
		if rec, ok := s.cfg.Store.(interface {
			RecordStageRunBrake(ctx context.Context, stageRunID, fingerprint, tail, brakeReason string) error
		}); ok {
			_ = rec.RecordStageRunBrake(ctx, sr.ID, brake.Fingerprint, brake.FailureTail, brake.BrakeReason)
		}
		if st, ok := svcScope(c, *wi).Stages[sr.Stage]; ok && brake.AllowRetry {
			if _, err := s.svcAppendEvent(ctx, wi.ID, "stage.retry", "system", "system:foreman", sr.ID, "", "", map[string]any{
				"stage": sr.Stage, "error_code": sr.ErrorCode,
				"failure_fingerprint": brake.Fingerprint, "failure_tail": brake.FailureTail,
			}); err != nil {
				return err
			}
			// Same attempt number: attempts count reworks after a rejection.
			return s.svcRunStage(ctx, wi, st, snap, "", "system:foreman", sr.Attempt)
		}
		if brake.BrakeReason == BrakeReasonSameFailureTwice || brake.BrakeReason == BrakeReasonSpendCap {
			_, _ = s.svcAppendEvent(ctx, wi.ID, "stage.loop_brake", "system", "system:foreman", sr.ID, "", "", map[string]any{
				"stage": sr.Stage, "stage_run_id": sr.ID, "brake_reason": brake.BrakeReason,
				"failure_fingerprint": brake.Fingerprint, "failure_tail": brake.FailureTail,
			})
			s.svcAudit(ctx, *wi, "system:foreman", "stage.loop_brake", sr.RunID, "blocked", brake.BrakeReason)
			return s.svcTransition(ctx, wi, "", StateAwaitingHuman, brake.BrakeReason, sr.Stage, "", "system", "system:foreman", map[string]any{
				"stage_run_id": sr.ID, "brake_reason": brake.BrakeReason, "failure_fingerprint": brake.Fingerprint,
			})
		}
		return s.svcTransition(ctx, wi, "", StateBlocked, "stage_failed", sr.Stage, "", "system", "system:foreman", map[string]any{
			"stage_run_id": sr.ID, "brake_reason": brake.BrakeReason,
		})
	}
	// If stage.completed was already recorded for this stage_run (e.g. resuming
	// after a gate decision), proceed directly to gate/transition evaluation.
	if s.svcHasStageEvent(ctx, wi.ID, sr.ID, "stage.completed") {
		return s.svcAfterStage(ctx, wi, &sr, c, snap, "system:foreman")
	}
	out := sr.OutputJSON
	if out == nil {
		out = map[string]any{}
	}
	payload := map[string]any{
		"stage_run_id": sr.ID, "run_id": sr.RunID, "worker": sr.Worker,
		"summary": out["summary"], "output_keys": svcMapKeys(out),
	}
	pr, _ := out["pr_url"].(string)
	br, _ := out["branch"].(string)
	if svcValidateResultRefs(pr, br, "") == nil {
		if pr != "" {
			wi.Result["pr_url"] = pr
			payload["pr_url"] = pr
		}
		if br != "" {
			wi.Result["branch"] = br
			payload["branch"] = br
		}
	} else {
		payload["output_parse_error"] = "invalid_result_refs"
	}
	if err := s.cfg.Store.Save(ctx, *wi); err != nil {
		return err
	}
	if _, err := s.svcAppendEvent(ctx, wi.ID, "stage.completed", "foreman", "system:foreman", sr.ID, "", "", payload); err != nil {
		return err
	}
	if touched := VerifyForbiddenTouched(out); len(touched) > 0 {
		_, _ = s.svcAppendEvent(ctx, wi.ID, "stage.policy_violation", "system", "system:foreman", sr.ID, "", "", map[string]any{
			"stage_run_id": sr.ID, "run_id": sr.RunID, "stage": sr.Stage, "forbidden_touched": touched,
		})
		s.svcAudit(ctx, *wi, "system:foreman", "stage.policy_violation", sr.RunID, "denied", "forbidden_paths="+strings.Join(touched, ","))
	}
	if s.cfg.RecordRiskAssessment != nil {
		if verifyMap, ok := out[verifyOutputKey].(map[string]any); ok && verifyMap["risk_level"] != nil {
			s.cfg.RecordRiskAssessment(ctx, *wi, sr, verifyMap)
		}
	}
	s.svcScoreVerifiedOutput(ctx, *wi, &sr, out)
	s.svcAudit(ctx, *wi, "system:foreman", "stage.completed", sr.RunID, "ok", "")
	return s.svcAfterStage(ctx, wi, &sr, c, snap, "system:foreman")
}

func svcMapKeys(m map[string]any) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

// svcAfterStage evaluates gates in declaration order, then transitions.
func (s *Service) svcAfterStage(ctx context.Context, wi *WorkItem, sr *StageRun, c *blueprint.Compiled, snap definition.Snapshot, actorID string) error {
	sc := svcScope(c, *wi)
	st, ok := sc.Stages[sr.Stage]
	if !ok {
		return fmt.Errorf("%w: stage %q", ErrBlueprintInvalid, sr.Stage)
	}
	if sr.ID != "" {
	gates:
		for _, gateName := range sc.GateOrder[sr.Stage] {
			var gspec *blueprint.GateSpec
			for i := range st.Gates {
				if st.Gates[i].Name == gateName {
					gspec = &st.Gates[i]
					break
				}
			}
			if gspec == nil {
				continue
			}
			latest, err := s.cfg.Store.LatestGateDecision(ctx, sr.ID, gateName)
			if err != nil {
				return err
			}
			if latest != nil {
				switch latest.Decision {
				case DecisionApproved, DecisionNotOpened:
					continue
				case DecisionChangesRequested:
					break gates // a rejection ends the review; later gates stay closed
				case DecisionPending:
					return nil // wait for human decision
				case DecisionExpired:
					return s.svcOpenGate(ctx, wi, sr, *gspec, latest.Attempt+1, "", actorID)
				}
			}
			if gspec.When == "" {
				ev, err := s.svcEvidence(ctx, wi, EvidenceGateWhen, MethodDeterministic, sr.Stage, nil, map[string]any{"gate_open": true}, "gate has no when condition", nil, "", "", "")
				if err != nil {
					return err
				}
				return s.svcOpenGate(ctx, wi, sr, *gspec, 1, ev.ID, actorID)
			}
			if handled, skipped, err := s.svcTryDecision2GateWhen(ctx, wi, sr, *gspec, actorID); handled {
				if err != nil {
					return err
				}
				if skipped {
					continue
				}
				return nil
			}
			if err := s.svcDispatchForeman(ctx, wi, snap, sr.Stage, sc.Worker, PurposeGateWhen, nil, gateName, sr.ID, actorID, 1); err != nil {
				return err
			}
			return nil
		}
	}
	return s.svcTransitionEval(ctx, wi, sr, c, snap, actorID)
}

func (s *Service) svcOpenGate(ctx context.Context, wi *WorkItem, sr *StageRun, g blueprint.GateSpec, attempt int, evidenceID, actorID string) error {
	gateID, err := svcNewID("gate_")
	if err != nil {
		return err
	}
	approvalID := ""
	if s.cfg.Approvals != nil {
		aprID, err := svcNewID("apr_")
		if err != nil {
			return err
		}
		ttl := s.cfg.GateTTLSeconds
		a := capability.Approval{
			ID: aprID, TaskID: "wi:" + wi.ID, RunID: "", PrincipalID: "system:foreman",
			WorkspaceID: wi.WorkspaceID, Action: "factory.gate", RiskClass: capability.RiskWriteShared,
			State:     capability.ApprovalPending,
			ExpiresAt: s.cfg.Now().Add(time.Duration(ttl) * time.Second), CreatedAt: s.cfg.Now(),
			Payload: map[string]any{
				"work_item_id": wi.ID, "stage": sr.Stage, "gate_id": gateID,
				"gate": g.Name, "stage_run_id": sr.ID, "attempt": attempt,
				"prompt": g.Prompt, "outputs": g.Outputs,
			},
		}
		if err := s.cfg.Approvals.Create(ctx, a); err != nil {
			log.Printf("workitem: gate_open_failed wi=%s stage=%s gate=%s: %v", wi.ID, sr.Stage, g.Name, err)
			return s.svcTransition(ctx, wi, "", StateBlocked, "gate_open_failed", sr.Stage, evidenceID, "system", actorID, map[string]any{"error": err.Error()})
		}
		approvalID = aprID
	}
	gd, err := s.cfg.Store.CreateGateDecision(ctx, GateDecision{
		ID: gateID, WorkItemID: wi.ID, StageRunID: sr.ID, Stage: sr.Stage, Gate: g.Name,
		Attempt: attempt, ApprovalID: approvalID, Decision: DecisionPending,
		Prompt: g.Prompt, Outputs: g.Outputs, WhenText: g.When,
		EvidenceID: evidenceID, OpenedBy: "system:foreman", OpenedAt: s.cfg.Now().UTC(),
	})
	if err != nil {
		return err
	}
	if _, err := s.svcAppendEvent(ctx, wi.ID, "gate.opened", "foreman", "system:foreman", sr.ID, gd.ID, evidenceID, map[string]any{
		"gate_id": gd.ID, "gate": g.Name, "stage": sr.Stage, "stage_run_id": sr.ID, "approval_id": approvalID, "attempt": attempt,
	}); err != nil {
		return err
	}
	return s.svcTransition(ctx, wi, "", StateAwaitingGate, "gate_opened", sr.Stage, evidenceID, "foreman", "system:foreman", map[string]any{"gate_id": gd.ID})
}

func (s *Service) svcTransitionEval(ctx context.Context, wi *WorkItem, sr *StageRun, c *blueprint.Compiled, snap definition.Snapshot, actorID string) error {
	sc := svcScope(c, *wi)
	st, ok := sc.Stages[sr.Stage]
	if !ok {
		return fmt.Errorf("%w: stage %q", ErrBlueprintInvalid, sr.Stage)
	}
	candidates := st.To
	// The gates decide before any edge does: a rejection must never take the
	// single outgoing edge.
	rejected, override := s.svcGateVerdict(ctx, sr.ID, st)
	if override != "" {
		ev, err := s.svcEvidence(ctx, wi, EvidenceTransition, MethodDeterministic, sr.Stage, candidates, map[string]any{"to": override}, "gate x-aegis override", nil, "", "", "")
		if err != nil {
			return err
		}
		return s.svcEnterTarget(ctx, wi, c, snap, override, ev.ID, actorID)
	}
	if rejected != nil {
		return s.svcRework(ctx, wi, sr, c, st, snap, *rejected, actorID)
	}
	if len(candidates) == 0 {
		// No outgoing edge: ask the human rather than guessing.
		return s.svcAskHuman(ctx, wi, "No outgoing transition matches; please advise.", sr.Stage, actorID)
	}
	// Deterministic fast-path: single unconditional string edge.
	if len(candidates) == 1 && candidates[0].When == "" {
		ev, err := s.svcEvidence(ctx, wi, EvidenceTransition, MethodDeterministic, sr.Stage, candidates, map[string]any{"to": candidates[0].Target}, "single unconditional edge", nil, "", "", "")
		if err != nil {
			return err
		}
		return s.svcEnterTarget(ctx, wi, c, snap, candidates[0].Target, ev.ID, actorID)
	}
	chosen, open := blueprint.RouteByData(candidates, MergeTrustedOutputs(sr.OutputText, sr.OutputJSON))
	if chosen != nil {
		// Enforce loop brakes (same failure twice, spend cap, and Gemini Decision 2
		// flaky/infra triage) before looping back into the same stage on verify refusal.
		if chosen.Target == sr.Stage && sr.ID != "" {
			brake, err := s.svcEvaluateVerifyRefusalBrake(ctx, *wi, *sr)
			if err != nil {
				return err
			}
			if !brake.AllowRetry {
				_, _ = s.svcAppendEvent(ctx, wi.ID, "stage.loop_brake", "system", "system:foreman", sr.ID, "", "", map[string]any{
					"stage": sr.Stage, "stage_run_id": sr.ID, "brake_reason": brake.BrakeReason,
					"failure_fingerprint": brake.Fingerprint, "failure_tail": brake.FailureTail,
					"triage_category": brake.TriageCategory, "triage_confidence": brake.TriageConf,
				})
				s.svcAudit(ctx, *wi, "system:foreman", "stage.loop_brake", sr.RunID, "blocked", brake.BrakeReason)
				return s.svcTransition(ctx, wi, "", StateAwaitingHuman, brake.BrakeReason, sr.Stage, "", "system", "system:foreman", map[string]any{
					"stage_run_id": sr.ID, "brake_reason": brake.BrakeReason,
					"failure_fingerprint": brake.Fingerprint, "triage_category": brake.TriageCategory,
				})
			}
		}
		ev, err := s.svcEvidence(ctx, wi, EvidenceTransition, MethodData, sr.Stage, candidates,
			map[string]any{"to": chosen.Target, "rule_index": chosen.Index}, "x-aegis.if on output "+chosen.If.Output, nil, "", "", "")
		if err != nil {
			return err
		}
		return s.svcEnterTarget(ctx, wi, c, snap, chosen.Target, ev.ID, actorID)
	}
	if len(open) == 0 {
		return s.svcAskHuman(ctx, wi, "The stage outputs rule out every transition; please advise.", sr.Stage, actorID)
	}
	if handled, err := s.svcTryDecision2Transition(ctx, wi, sr, c, snap, open, actorID); handled {
		return err
	}
	return s.svcDispatchForeman(ctx, wi, snap, sr.Stage, sc.Worker, PurposeTransition, open, "", sr.ID, actorID, 1)
}

// maxReworks bounds how often a rejected stage without onChangesRequested is
// run again before a human is asked.
const maxReworks = 2

// svcGateVerdict reads the decided gates of one stage run. A rejection wins over
// any approval; the returned target is the blueprint's override, if it has one.
func (s *Service) svcGateVerdict(ctx context.Context, stageRunID string, st blueprint.StageSpec) (rejected *GateDecision, target string) {
	for _, g := range st.Gates {
		gd, err := s.cfg.Store.LatestGateDecision(ctx, stageRunID, g.Name)
		if err != nil || gd == nil {
			continue
		}
		if gd.Decision == DecisionChangesRequested {
			return gd, svcGateOverride(st, gd)
		}
		if t := svcGateOverride(st, gd); t != "" {
			target = t
		}
	}
	return nil, target
}

func (s *Service) svcRework(ctx context.Context, wi *WorkItem, sr *StageRun, c *blueprint.Compiled, st blueprint.StageSpec, snap definition.Snapshot, gd GateDecision, actorID string) error {
	if sr.Attempt > maxReworks {
		return s.svcAskHuman(ctx, wi, fmt.Sprintf("Stage %q was rejected at gate %q %d times. Last reason: %s. How should it proceed?",
			st.Name, gd.Gate, sr.Attempt, gd.Reason), st.Name, actorID)
	}
	ev, err := s.svcEvidence(ctx, wi, EvidenceTransition, MethodDeterministic, st.Name, st.To,
		map[string]any{"to": st.Name, "rework": true}, "gate rejected: run the stage again", nil, "", "", "")
	if err != nil {
		return err
	}
	if st.IsGroup {
		return s.svcEnterTarget(ctx, wi, c, snap, st.Name, ev.ID, actorID)
	}
	return s.svcRunStage(ctx, wi, st, snap, ev.ID, actorID, sr.Attempt+1)
}

func svcGateOverride(st blueprint.StageSpec, gd *GateDecision) string {
	key := ""
	if gd.Decision == DecisionApproved {
		key = "onApprove"
	} else if gd.Decision == DecisionChangesRequested {
		key = "onChangesRequested"
	}
	for _, g := range st.Gates {
		if g.Name != gd.Gate {
			continue
		}
		if key == "onApprove" {
			return g.OnApprove
		}
		if key == "onChangesRequested" {
			return g.OnChangesRequested
		}
	}
	return ""
}

func (s *Service) svcDispatchForeman(ctx context.Context, wi *WorkItem, snap definition.Snapshot, stageName, foreman, purpose string, candidates []blueprint.Edge, gateName, subject, actorID string, attempt int) error {
	if foreman == "" {
		foreman = "foreman"
	}
	storedPurpose := purpose
	if purpose == PurposeGateWhen && gateName != "" {
		storedPurpose = PurposeGateWhen + ":" + gateName
	}
	spec := blueprint.StageSpec{
		Name: stageName, Worker: foreman,
		Prompt: svcForemanPrompt(*wi, purpose, candidates, gateName),
		To:     candidates,
	}
	if stopped, err := s.svcStopBlocked(ctx, wi, stageName, "", actorID); stopped || err != nil {
		return err
	}
	later := pendingDispatch{Stage: stageName, Attempt: attempt, Foreman: foreman, Purpose: purpose, Gate: gateName, Subject: subject, Candidates: candidates}
	hold, err := s.svcEngineHold(ctx, *wi, snap, spec, &later)
	if err != nil {
		return err
	}
	if hold != nil {
		return s.svcDefer(ctx, wi, later, hold, actorID)
	}
	svcClearPending(wi)
	_, reason, err := s.svcDispatch(ctx, wi, snap, stageName, spec, KindForemanTurn, storedPurpose, foreman, subject, actorID, attempt)
	if err != nil {
		if reason == "dispatch_failed" {
			log.Printf("workitem: dispatch_failed foreman wi=%s stage=%s worker=%s: %v", wi.ID, stageName, foreman, err)
			return s.svcTransition(ctx, wi, "", StateBlocked, "dispatch_failed", stageName, "", "system", actorID, map[string]any{"error": err.Error()})
		}
		return err
	}
	return nil
}

func svcForemanPrompt(wi WorkItem, purpose string, candidates []blueprint.Edge, gateName string) string {
	var b strings.Builder
	b.WriteString("You are the foreman for work item ")
	b.WriteString(wi.ID)
	b.WriteString(": ")
	b.WriteString(wi.Title)
	b.WriteString("\n")
	b.WriteString(wi.Body)
	b.WriteString("\nPurpose: ")
	b.WriteString(purpose)
	if gateName != "" {
		b.WriteString("\nGate: ")
		b.WriteString(gateName)
	}
	b.WriteString("\nCandidates (ordered, first match):\n")
	if len(candidates) == 0 {
		b.WriteString("(none — do not invent targets; respond with ask_human or summarize status)\n")
	} else {
		for _, e := range candidates {
			fmt.Fprintf(&b, "%d. to=%s when=%s\n", e.Index, e.Target, e.When)
		}
	}
	b.WriteString("\nStay strictly focused on the work item above. Do NOT inspect or grep the repository to reverse-engineer AEGIS internals (aegis-decision, followup, gate_skip, etc.).")
	b.WriteString("\nRespond with a fenced ```aegis-decision JSON block: {\"action\":\"advance\",\"to\":\"...\",\"rule_index\":0,\"why\":\"...\",\"confidence\":0.9} or {\"action\":\"ask_human\",\"question\":\"...\"} or {\"action\":\"gate_skip\"}/{\"action\":\"gate_open\"}.")
	return b.String()
}

func svcForemanCandidates(sr StageRun, wi WorkItem, sc *blueprint.Compiled) (string, []blueprint.Edge) {
	switch strings.SplitN(sr.Purpose, ":", 2)[0] {
	case PurposeEntry:
		return wi.CurrentStage, sc.Start
	case PurposeFollowup, PurposeHandBack:
		return wi.CurrentStage, svcResumeEdges(sc, wi.CurrentStage)
	}
	return sr.Stage, sc.Stages[sr.Stage].To
}

// svcTurnContext returns what a foreman turn decided about.
func (s *Service) svcTurnContext(ctx context.Context, sr StageRun, wi WorkItem, sc *blueprint.Compiled) (stage string, candidates []blueprint.Edge, gateName string, err error) {
	stage, candidates = svcForemanCandidates(sr, wi, sc)
	// A foreman must not take an edge the stage outputs already ruled out.
	if sr.Purpose == PurposeTransition && sr.SubjectStageRunID != "" {
		subject, err := s.cfg.Store.GetStageRun(ctx, sr.SubjectStageRunID)
		if err != nil {
			return "", nil, "", fmt.Errorf("transition subject %q: %w", sr.SubjectStageRunID, err)
		}
		_, candidates = blueprint.RouteByData(candidates, MergeTrustedOutputs(subject.OutputText, subject.OutputJSON))
	}
	gateName, _ = strings.CutPrefix(sr.Purpose, PurposeGateWhen+":")
	if gateName == sr.Purpose {
		gateName = ""
	}
	return stage, candidates, gateName, nil
}

func (s *Service) svcHandleForemanTerminal(ctx context.Context, wi *WorkItem, sr StageRun, c *blueprint.Compiled, snap definition.Snapshot) error {
	if sr.State != "completed" {
		wi.ActiveStageRunID = ""
		return s.svcTransition(ctx, wi, "", StateBlocked, "foreman_failed", sr.Stage, "", "system", "system:foreman", nil)
	}
	env, ok := ParseDecisionEnvelope(sr.OutputText)
	sc := svcScope(c, *wi)
	stage, candidates, gateName, err := s.svcTurnContext(ctx, sr, *wi, sc)
	if err != nil {
		return err
	}
	if !ok {
		if sr.Attempt < 2 {
			// One retry with the same purpose and gate context (D11).
			return s.svcDispatchForeman(ctx, wi, snap, sr.Stage, sr.Worker, strings.SplitN(sr.Purpose, ":", 2)[0], candidates, gateName, sr.SubjectStageRunID, "system:foreman", sr.Attempt+1)
		}
		wi.ActiveStageRunID = ""
		return s.svcTransition(ctx, wi, "", StateFailed, "foreman_decision_invalid", stage, "", "system", "system:foreman", nil)
	}
	switch {
	case gateName != "":
		action, _ := env["action"].(string)
		// The gate belongs to the stage run that was judged, not to this turn.
		subject, err := s.cfg.Store.GetStageRun(ctx, sr.SubjectStageRunID)
		if err != nil {
			return fmt.Errorf("gate_when subject %q: %w", sr.SubjectStageRunID, err)
		}
		wi.ActiveStageRunID = subject.ID
		if err := s.cfg.Store.Save(ctx, *wi); err != nil {
			return err
		}
		st := sc.Stages[subject.Stage]
		var gspec *blueprint.GateSpec
		for i := range st.Gates {
			if st.Gates[i].Name == gateName {
				gspec = &st.Gates[i]
			}
		}
		if gspec == nil {
			return fmt.Errorf("%w: gate_when context missing", ErrBlueprintInvalid)
		}
		if action == gateActionSkip {
			ev, err := s.svcEvidence(ctx, wi, EvidenceGateWhen, MethodForeman, subject.Stage, nil, map[string]any{"gate_skip": true}, "foreman skipped gate", nil, sr.RunID, sr.Worker, "")
			if err != nil {
				return err
			}
			if _, err := s.cfg.Store.CreateGateDecision(ctx, GateDecision{
				ID: mustID("gate_"), WorkItemID: wi.ID, StageRunID: subject.ID, Stage: subject.Stage,
				Gate: gspec.Name, Decision: DecisionNotOpened, Prompt: gspec.Prompt, Outputs: gspec.Outputs,
				EvidenceID: ev.ID, OpenedBy: "system:foreman", OpenedAt: s.cfg.Now().UTC(),
			}); err != nil {
				return err
			}
			return s.svcAfterStage(ctx, wi, &subject, c, snap, "foreman")
		}
		ev, err := s.svcEvidence(ctx, wi, EvidenceGateWhen, MethodForeman, subject.Stage, nil, map[string]any{"gate_open": true}, "foreman opened gate", nil, sr.RunID, sr.Worker, "")
		if err != nil {
			return err
		}
		return s.svcOpenGate(ctx, wi, &subject, *gspec, 1, ev.ID, "foreman")
	default:
		action, idx, target, err := ValidateDecisionEnvelope(env, candidates)
		if err != nil {
			if sr.Attempt < 2 {
				return s.svcDispatchForeman(ctx, wi, snap, sr.Stage, sr.Worker, sr.Purpose, candidates, "", sr.SubjectStageRunID, "system:foreman", sr.Attempt+1)
			}
			wi.ActiveStageRunID = ""
			return s.svcTransition(ctx, wi, "", StateFailed, "foreman_decision_invalid", stage, "", "system", "system:foreman", nil)
		}
		if action == "ask_human" {
			wi.ActiveStageRunID = ""
			return s.svcAskHuman(ctx, wi, target, stage, "foreman")
		}
		ev, err := s.svcEvidence(ctx, wi, EvidenceTransition, MethodForeman, stage, candidates, map[string]any{"to": target, "rule_index": idx},
			fmt.Sprint(env["why"]), floatPtr(env["confidence"]), sr.RunID, sr.Worker, fmt.Sprint(env["model"]))
		if err != nil {
			return err
		}
		return s.svcEnterTarget(ctx, wi, c, snap, target, ev.ID, "foreman")
	}
}

func (s *Service) svcPollPendingGates(ctx context.Context, wi *WorkItem, c *blueprint.Compiled, snap definition.Snapshot) error {
	if s.cfg.Approvals == nil {
		return nil
	}
	gates, err := s.cfg.Store.OpenGates(ctx, wi.ID)
	if err != nil {
		return err
	}
	for _, g := range gates {
		if g.ApprovalID == "" {
			continue
		}
		a, err := s.cfg.Approvals.Get(ctx, g.ApprovalID)
		if err != nil || !a.State.Terminal() {
			continue
		}
		if err := s.svcApplyGateApproval(ctx, wi, g, a); err != nil {
			return err
		}
	}
	return nil
}

func floatPtr(v any) *float64 {
	f, ok := v.(float64)
	if !ok {
		return nil
	}
	return &f
}

func mustID(prefix string) string {
	id, err := svcNewID(prefix)
	if err != nil {
		return prefix + fmt.Sprintf("%d", time.Now().UnixNano())
	}
	return id
}
