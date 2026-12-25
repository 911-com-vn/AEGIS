package workitem

import (
	"context"
	"encoding/json"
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
	gateActionOpen = "gate_open"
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
	b, ok := s.cfg.Store.(txBeginner)
	if !ok {
		return fn(ctx)
	}
	tx, err := b.BeginTx(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := fn(WithTx(ctx, tx)); err != nil {
		return err
	}
	return tx.Commit(ctx)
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
		compiled, snap, err := s.svcCompile(ctx, wi)
		if err != nil {
			return err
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
				if sr.State == "queued" || sr.State == "running" {
					if sr.StartedAt != nil && s.cfg.Now().Sub(*sr.StartedAt) > s.cfg.StageTimeout {
						return svcStageTimeoutBlock(ctx, s, &wi, sr, "stage_timeout", "system")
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
	if startStage, ok := wi.SourceRef["start_stage"].(string); ok && startStage != "" {
		return s.svcEnterTarget(ctx, wi, c, snap, startStage, "system", actorID)
	}
	if len(c.Start) == 1 && c.Start[0].When == "" {
		ev, err := s.svcEvidence(ctx, wi, EvidenceEntry, MethodDeterministic, "", c.Start, map[string]any{"to": c.Start[0].Target}, "single start edge", nil, "", "", "")
		if err != nil {
			return err
		}
		return s.svcEnterTarget(ctx, wi, c, snap, c.Start[0].Target, ev.ID, actorID)
	}
	if err := s.svcDispatchForeman(ctx, wi, snap, "entry", c.Worker, PurposeEntry, c.Start, "", actorID, 1); err != nil {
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
		return s.svcComplete(ctx, wi, "blueprint_end", actorID, decisionID)
	}
	st, ok := c.Stages[target]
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
		sub := *st.Scope
		sub.ScopePath = append(append([]string{}, wi.CurrentScopeNames()...), st.Name)
		return s.svcEntry(ctx, wi, &sub, snap, actorID)
	}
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
	_, failReason, err := s.svcDispatch(ctx, wi, snap, st.Name, st, KindStage, "", st.Worker, actorID, 1)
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
	_, ok := c.Stages[frame.Group]
	if !ok {
		return fmt.Errorf("%w: scope group %q", ErrBlueprintInvalid, frame.Group)
	}
	wi.CurrentStage = frame.Group
	if err := s.cfg.Store.Save(ctx, *wi); err != nil {
		return err
	}
	return s.svcAfterStage(ctx, wi, &StageRun{Stage: frame.Group, Kind: KindStage, Worker: frame.Worker}, c, snap, actorID)
}

func (s *Service) svcHandleTerminalRun(ctx context.Context, wi *WorkItem, sr StageRun, c *blueprint.Compiled, snap definition.Snapshot) error {
	if sr.Kind == KindForemanTurn {
		return s.svcHandleForemanTerminal(ctx, wi, sr, c, snap)
	}
	if sr.State != "completed" {
		wi.ActiveStageRunID = ""
		if !s.svcHasStageEvent(ctx, wi.ID, sr.ID, "stage.failed") {
			_, _ = s.svcAppendEvent(ctx, wi.ID, "stage.failed", "foreman", "system:foreman", sr.ID, "", "", map[string]any{
				"stage_run_id": sr.ID, "run_id": sr.RunID, "error_code": sr.ErrorCode, "error_message": sr.ErrorMessage,
			})
			s.svcAudit(ctx, *wi, "system:foreman", "stage.failed", sr.RunID, "failed", sr.ErrorCode)
		}
		return s.svcTransition(ctx, wi, "", StateBlocked, "stage_failed", sr.Stage, "", "system", "system:foreman", map[string]any{"stage_run_id": sr.ID})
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
	st, ok := c.Stages[sr.Stage]
	if !ok {
		return fmt.Errorf("%w: stage %q", ErrBlueprintInvalid, sr.Stage)
	}
	if sr.ID != "" {
		for _, gateName := range c.GateOrder[sr.Stage] {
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
				case DecisionApproved, DecisionChangesRequested, DecisionNotOpened:
					continue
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
			if err := s.svcDispatchForeman(ctx, wi, snap, "gate_when", c.Worker, PurposeGateWhen, nil, gateName, actorID, 1); err != nil {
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
			State: capability.ApprovalPending,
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
	st, ok := c.Stages[sr.Stage]
	if !ok {
		return fmt.Errorf("%w: stage %q", ErrBlueprintInvalid, sr.Stage)
	}
	candidates := st.To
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
	// Gate x-aegis target fast-path (D3): find the last decided gate by name.
	if target := s.svcDecidedGateTarget(ctx, sr.ID, st); target != "" {
		ev, err := s.svcEvidence(ctx, wi, EvidenceTransition, MethodDeterministic, sr.Stage, candidates, map[string]any{"to": target}, "gate x-aegis override", nil, "", "", "")
		if err != nil {
			return err
		}
		return s.svcEnterTarget(ctx, wi, c, snap, target, ev.ID, actorID)
	}
	return s.svcDispatchForeman(ctx, wi, snap, PurposeTransition, c.Worker, PurposeTransition, candidates, sr.Stage, actorID, 1)
}

func (s *Service) svcDecidedGateTarget(ctx context.Context, stageRunID string, st blueprint.StageSpec) string {
	target := ""
	for _, g := range st.Gates {
		gd, err := s.cfg.Store.LatestGateDecision(ctx, stageRunID, g.Name)
		if err != nil || gd == nil {
			continue
		}
		if t := svcGateOverride(st, gd); t != "" {
			target = t
		}
	}
	return target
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

func (s *Service) svcDispatchForeman(ctx context.Context, wi *WorkItem, snap definition.Snapshot, stageName, foreman, purpose string, candidates []blueprint.Edge, gateName, actorID string, attempt int) error {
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
	_, reason, err := s.svcDispatch(ctx, wi, snap, stageName, spec, KindForemanTurn, storedPurpose, foreman, actorID, attempt)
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

func svcForemanCandidates(sr StageRun, wi WorkItem, c *blueprint.Compiled) (string, []blueprint.Edge) {
	stage := wi.CurrentStage
	base := strings.SplitN(sr.Purpose, ":", 2)[0]
	if base == PurposeEntry {
		return stage, c.Start
	}
	if _, ok := c.Stages[stage]; !ok && sr.Stage != "" {
		stage = sr.Stage
	}
	return stage, c.Stages[stage].To
}

func (s *Service) svcHandleForemanTerminal(ctx context.Context, wi *WorkItem, sr StageRun, c *blueprint.Compiled, snap definition.Snapshot) error {
	if sr.State != "completed" {
		wi.ActiveStageRunID = ""
		return s.svcTransition(ctx, wi, "", StateBlocked, "foreman_failed", wi.CurrentStage, "", "system", "system:foreman", nil)
	}
	env, ok := ParseDecisionEnvelope(sr.OutputText)
	stage, candidates := svcForemanCandidates(sr, *wi, c)
	gateName := ""
	if strings.HasPrefix(sr.Purpose, PurposeGateWhen+":") {
		gateName = strings.TrimPrefix(sr.Purpose, PurposeGateWhen+":")
	}
	if !ok {
		if sr.Attempt < 2 {
			// One retry with the same purpose and gate context (D11).
			return s.svcDispatchForeman(ctx, wi, snap, stage, sr.Worker, sr.Purpose, candidates, gateName, "system:foreman", sr.Attempt+1)
		}
		wi.ActiveStageRunID = ""
		return s.svcTransition(ctx, wi, "", StateFailed, "foreman_decision_invalid", stage, "", "system", "system:foreman", nil)
	}
	lastStageRunID := wi.ActiveStageRunID
	switch {
	case gateName != "":
		action, _ := env["action"].(string)
		st := c.Stages[wi.CurrentStage]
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
			ev, err := s.svcEvidence(ctx, wi, EvidenceGateWhen, MethodForeman, wi.CurrentStage, nil, map[string]any{"gate_skip": true}, "foreman skipped gate", nil, sr.RunID, sr.Worker, "")
			if err != nil {
				return err
			}
			if _, err := s.cfg.Store.CreateGateDecision(ctx, GateDecision{
				ID: mustID("gate_"), WorkItemID: wi.ID, StageRunID: lastStageRunID, Stage: wi.CurrentStage,
				Gate: gspec.Name, Decision: DecisionNotOpened, Prompt: gspec.Prompt, Outputs: gspec.Outputs,
				EvidenceID: ev.ID, OpenedBy: "system:foreman", OpenedAt: s.cfg.Now().UTC(),
			}); err != nil {
				return err
			}
			return s.svcAfterStage(ctx, wi, &StageRun{ID: lastStageRunID, Stage: wi.CurrentStage, Kind: KindStage}, c, snap, "foreman")
		}
		ev, err := s.svcEvidence(ctx, wi, EvidenceGateWhen, MethodForeman, wi.CurrentStage, nil, map[string]any{"gate_open": true}, "foreman opened gate", nil, sr.RunID, sr.Worker, "")
		if err != nil {
			return err
		}
		return s.svcOpenGate(ctx, wi, &StageRun{ID: lastStageRunID, Stage: wi.CurrentStage, Kind: KindStage}, *gspec, 1, ev.ID, "foreman")
	default:
		action, idx, target, err := ValidateDecisionEnvelope(env, candidates)
		if err != nil {
			if sr.Attempt < 2 {
				return s.svcDispatchForeman(ctx, wi, snap, stage, sr.Worker, sr.Purpose, candidates, "", "system:foreman", sr.Attempt+1)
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

func (s *Service) svcAdvanceFromStage(ctx context.Context, wi *WorkItem, stage string, c *blueprint.Compiled, snap definition.Snapshot, actorID string) error {
	if stage == "" {
		stage = wi.CurrentStage
	}
	sr := &StageRun{WorkItemID: wi.ID, Stage: stage, Kind: KindStage}
	return s.svcAfterStage(ctx, wi, sr, c, snap, actorID)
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

var _ = json.Marshal
