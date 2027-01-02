package workitem

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/aegis/aegis/internal/capability"
	"github.com/aegis/aegis/internal/factory/blueprint"
	"github.com/aegis/aegis/internal/factory/definition"
)

func (s *Service) svcEvidence(ctx context.Context, wi *WorkItem, kind, method, stage string, candidates []blueprint.Edge, chosen map[string]any, rationale string, confidence *float64, judgeRunID, worker, model string) (Evidence, error) {
	if candidates == nil {
		candidates = []blueprint.Edge{}
	}
	if chosen == nil {
		chosen = map[string]any{}
	}
	raw, _ := json.Marshal(map[string]any{"kind": kind, "method": method, "stage": stage, "candidates": candidates, "chosen": chosen, "rationale": rationale})
	id, err := svcNewID("dev_")
	if err != nil {
		return Evidence{}, err
	}
	return s.cfg.Store.CreateEvidence(ctx, Evidence{
		ID: id, WorkItemID: wi.ID, Kind: kind, Method: method, Stage: stage,
		Candidates: svcEdgeMaps(candidates), Chosen: chosen, Rationale: rationale,
		Confidence: confidence, InputsSHA256: svcEvidenceInputsSHA(string(raw), wi.Body, judgeRunID),
		JudgeRunID: judgeRunID, Worker: worker, Model: model, CreatedAt: s.cfg.Now().UTC(),
	})
}

// svcValidateResultRefs rejects untrusted PR URLs/branches from stage output
// or hand-back before they enter work_items.result (F16-F3 prompt injection).
func svcValidateResultRefs(prURL, branch, headSHA string) error {
	if prURL != "" {
		if len(prURL) > 512 || !strings.HasPrefix(prURL, "https://") {
			return ErrInvalidRequest
		}
	}
	if branch != "" && (len(branch) > 128 || strings.ContainsAny(branch, " \t\r\n..~^:?*[\\")) {
		return ErrInvalidRequest
	}
	if headSHA != "" {
		if len(headSHA) != 40 {
			return ErrInvalidRequest
		}
		for _, r := range headSHA {
			if !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'f')) {
				return ErrInvalidRequest
			}
		}
	}
	return nil
}

func svcEdgeMaps(edges []blueprint.Edge) []map[string]any {
	out := make([]map[string]any, 0, len(edges))
	for _, e := range edges {
		out = append(out, map[string]any{"index": e.Index, "to": e.Target, "when": e.When})
	}
	return out
}

func (s *Service) svcAskHuman(ctx context.Context, wi *WorkItem, question, stage, actorID string) error {
	return s.svcAsk(ctx, wi, Message{Role: "foreman", ActorType: "foreman", ActorID: "system:foreman", Body: question}, stage, actorID)
}

// svcAsk posts a question and leaves the item waiting for a person.
func (s *Service) svcAsk(ctx context.Context, wi *WorkItem, q Message, stage, actorID string) error {
	q.WorkItemID, q.MessageKind, q.CreatedAt = wi.ID, "question", s.cfg.Now().UTC()
	msg, err := s.cfg.Store.AppendMessage(ctx, q)
	if err != nil {
		return err
	}
	if _, err := s.svcAppendEvent(ctx, wi.ID, "work_item.message", q.ActorType, q.ActorID, "", "", "", map[string]any{
		"message_id": msg.ID, "role": q.Role, "message_kind": "question", "actor_type": q.ActorType,
	}); err != nil {
		return err
	}
	if err := s.svcTransition(ctx, wi, "", StateAwaitingHuman, "ask_human", stage, "", q.ActorType, actorID, nil); err != nil {
		return err
	}
	s.svcReply(ctx, *wi, "question", q.Body, map[string]any{"message_id": msg.ID})
	return nil
}

func (s *Service) svcReply(ctx context.Context, wi WorkItem, kind, body string, refs map[string]any) {
	if s.cfg.ReplySink == nil || len(wi.SourceRef) == 0 {
		return
	}
	enriched := make(map[string]any, len(refs)+2)
	for k, v := range refs {
		enriched[k] = v
	}
	enriched["workspace_id"] = wi.WorkspaceID
	enriched["factory_id"] = wi.FactoryID
	_ = s.cfg.ReplySink.Send(ctx, Reply{WorkItemID: wi.ID, SourceRef: wi.SourceRef, Kind: kind, Body: body, Refs: enriched})
}

func (s *Service) svcComplete(ctx context.Context, wi *WorkItem, reason, actorID, decisionID string) error {
	if wi.State == StateDone {
		return nil
	}
	wi.ActiveStageRunID = ""
	if err := s.svcTransition(ctx, wi, "", StateDone, reason, wi.CurrentStage, decisionID, "system", actorID, map[string]any{
		"reason": reason, "pr_url": wi.Result["pr_url"], "merge_commit_sha": wi.Result["merge_commit_sha"],
	}); err != nil {
		return err
	}
	if pr, ok := wi.Result["pr_url"].(string); ok && pr != "" && reason == "blueprint_end" {
		if _, err := s.svcAppendEvent(ctx, wi.ID, "work_item.handoff", "foreman", "system:foreman", "", "", "", map[string]any{
			"direction": "to_human", "pr_url": pr, "branch": wi.Result["branch"],
		}); err != nil {
			return err
		}
		s.svcAudit(ctx, *wi, actorID, "work_item.handoff", "", "ok", "pr="+pr)
	}
	if _, err := s.svcAppendEvent(ctx, wi.ID, "work_item.completed", "system", actorID, "", "", "", map[string]any{
		"reason": reason, "pr_url": wi.Result["pr_url"], "merge_commit_sha": wi.Result["merge_commit_sha"],
	}); err != nil {
		return err
	}
	s.svcAudit(ctx, *wi, actorID, "work_item.completed", "", "ok", "reason="+reason)
	return nil
}

func (s *Service) followup(ctx context.Context, id, body, replyToMessageID string, budgetUSD float64, actorType, actorID string) (Message, WorkItem, error) {
	if strings.TrimSpace(body) == "" || len(body) > 32<<10 {
		return Message{}, WorkItem{}, ErrInvalidRequest
	}
	if actorType == "" {
		actorType = "human"
	}
	wi, err := s.cfg.Store.Lock(ctx, id)
	if err != nil {
		return Message{}, WorkItem{}, err
	}
	if wi.State == StateCancelled || wi.State == StateFailed {
		return Message{}, WorkItem{}, ErrWorkItemClosed
	}
	kind := "chat"
	if wi.State == StateAwaitingHuman || replyToMessageID != "" {
		kind = "answer"
	}
	if budgetUSD > 0 {
		newLimit := int64(budgetUSD * 1000)
		if s.cfg.Budget == nil || newLimit <= wi.BudgetLimitTenths || newLimit <= int64(s.cfg.Budget.Spent(wi.BudgetTaskID)) {
			return Message{}, WorkItem{}, ErrBudgetNotIncrease
		}
		wi.BudgetLimitTenths = newLimit
		if s.cfg.Budget != nil {
			s.cfg.Budget.SetLimit(wi.BudgetTaskID, int(wi.BudgetLimitTenths))
		}
		if err := s.cfg.Store.Save(ctx, wi); err != nil {
			return Message{}, WorkItem{}, err
		}
	}
	question := ""
	if kind == "answer" && actorType == "human" && s.cfg.OnDecision != nil {
		if question, err = s.svcOpenQuestion(ctx, wi.ID, replyToMessageID); err != nil {
			return Message{}, WorkItem{}, err
		}
	}
	msg, err := s.cfg.Store.AppendMessage(ctx, Message{
		WorkItemID: wi.ID, Role: "user", ActorType: actorType, ActorID: actorID,
		MessageKind: kind, Body: body, RefID: replyToMessageID, CreatedAt: s.cfg.Now().UTC(),
	})
	if err != nil {
		return Message{}, WorkItem{}, err
	}
	if _, err := s.svcAppendEvent(ctx, wi.ID, "work_item.message", actorType, actorID, "", "", "", map[string]any{
		"message_id": msg.ID, "role": "user", "message_kind": kind, "actor_type": actorType,
	}); err != nil {
		return Message{}, WorkItem{}, err
	}
	if question != "" {
		s.svcDecided(ctx, wi, Decision{Key: fmt.Sprintf("answer:%d", msg.ID), Text: "Answered an agent: " + body, Context: "The question: " + question, By: actorID})
	}
	switch wi.State {
	case StateAwaitingGate:
		// Follow-up during a gate only stores the message (§7.3).
		return msg, wi, nil
	case StateQueued, StateRunning:
		return msg, wi, nil
	case StateAwaitingHuman, StateBlocked, StateDone:
		from := wi.State
		if err := s.svcTransition(ctx, &wi, from, StateRunning, "followup", wi.CurrentStage, "", actorType, actorID, map[string]any{"message_id": msg.ID}); err != nil {
			return Message{}, WorkItem{}, err
		}
		compiled, snap, err := s.svcCompile(ctx, wi)
		if err != nil {
			return Message{}, WorkItem{}, err
		}
		if from == StateAwaitingHuman && wi.ActiveStageRunID != "" {
			sr, err := s.cfg.Store.GetStageRun(ctx, wi.ActiveStageRunID)
			if err != nil {
				return Message{}, WorkItem{}, err
			}
			if sr.ErrorCode == errNeedsInput {
				if err := s.svcHandleQuestion(ctx, &wi, sr, compiled, snap); err != nil {
					return Message{}, WorkItem{}, err
				}
				return msg, wi, nil
			}
		}
		stageName := wi.CurrentStage
		var candidates []blueprint.Edge
		if st, ok := compiled.Stages[stageName]; ok {
			// Offer the current stage first (to re-run it after a block/answer),
			// followed by its outgoing blueprint edges.
			candidates = make([]blueprint.Edge, 0, len(st.To)+1)
			candidates = append(candidates, blueprint.Edge{Index: 0, Target: stageName, When: "re-run " + stageName})
			for _, e := range st.To {
				if e.Target == stageName {
					continue
				}
				e.Index = len(candidates)
				candidates = append(candidates, e)
			}
		} else {
			candidates = compiled.Start
			if stageName == "" {
				stageName = "followup"
			}
		}
		if err := s.svcDispatchForeman(ctx, &wi, snap, stageName, compiled.Worker, PurposeFollowup, candidates, "", wi.ActiveStageRunID, actorID, 1); err != nil {
			return Message{}, WorkItem{}, err
		}
		return msg, wi, nil
	}
	return msg, wi, nil
}

func (s *Service) handBack(ctx context.Context, id, note, branch, prURL, headSHA, actorID string) (WorkItem, int64, int64, error) {
	if strings.TrimSpace(note) == "" || svcValidateResultRefs(prURL, branch, headSHA) != nil {
		return WorkItem{}, 0, 0, ErrInvalidRequest
	}
	wi, err := s.cfg.Store.Lock(ctx, id)
	if err != nil {
		return WorkItem{}, 0, 0, err
	}
	switch wi.State {
	case StateQueued, StateRunning:
		return WorkItem{}, 0, 0, ErrWorkItemBusy
	case StateAwaitingGate:
		return WorkItem{}, 0, 0, ErrGatePending
	case StateCancelled, StateFailed:
		return WorkItem{}, 0, 0, ErrWorkItemClosed
	}
	if prURL != "" {
		wi.Result["pr_url"] = prURL
	}
	if branch != "" {
		wi.Result["branch"] = branch
	}
	if headSHA != "" {
		wi.Result["head_sha"] = headSHA
	}
	if err := s.cfg.Store.Save(ctx, wi); err != nil {
		return WorkItem{}, 0, 0, err
	}
	msg, err := s.cfg.Store.AppendMessage(ctx, Message{
		WorkItemID: wi.ID, Role: "user", ActorType: "agent", ActorID: actorID,
		MessageKind: "handoff", Body: note, RefKind: "work_item", RefID: wi.ID, CreatedAt: s.cfg.Now().UTC(),
	})
	if err != nil {
		return WorkItem{}, 0, 0, err
	}
	payload := map[string]any{"direction": "to_factory", "note": note, "branch": branch, "pr_url": prURL, "head_sha": headSHA, "from_state": wi.State}
	ev, err := s.svcAppendEvent(ctx, wi.ID, "work_item.handoff", "agent", actorID, "", "", "", payload)
	if err != nil {
		return WorkItem{}, 0, 0, err
	}
	if err := s.svcTransition(ctx, &wi, "", StateRunning, "hand_back", wi.CurrentStage, "", "agent", actorID, nil); err != nil {
		return WorkItem{}, 0, 0, err
	}
	compiled, snap, err := s.svcCompile(ctx, wi)
	if err != nil {
		return WorkItem{}, 0, 0, err
	}
	if err := s.svcResumeForeman(ctx, &wi, compiled, snap, PurposeHandBack, actorID); err != nil {
		return WorkItem{}, 0, 0, err
	}
	s.svcAudit(ctx, wi, actorID, "work_item.handoff", "", "ok", "note_len="+fmt.Sprint(len(note)))
	return wi, ev.Seq, msg.ID, nil
}

func (s *Service) cancel(ctx context.Context, id, reason, actorID string) (WorkItem, []string, []string, error) {
	wi, err := s.cfg.Store.Lock(ctx, id)
	if err != nil {
		return WorkItem{}, nil, nil, err
	}
	if wi.State == StateDone || wi.State == StateFailed {
		return WorkItem{}, nil, nil, ErrWorkItemTerminal
	}
	if wi.State == StateCancelled {
		return wi, []string{}, []string{}, nil
	}
	runs := []string{}
	seenRuns := map[string]bool{}
	if allRuns, lerr := s.cfg.Store.ListStageRuns(ctx, wi.ID); lerr == nil {
		for _, sr := range allRuns {
			if sr.State == "queued" || sr.State == "running" {
				_, _ = s.cfg.Store.ClaimStageRunTerminal(ctx, sr.ID, "cancelled", "", nil, "cancelled", reason)
				if sr.RunID != "" && !seenRuns[sr.RunID] {
					seenRuns[sr.RunID] = true
					runs = append(runs, sr.RunID)
				}
			}
		}
	}
	if wi.ActiveStageRunID != "" {
		if sr, serr := s.cfg.Store.GetStageRun(ctx, wi.ActiveStageRunID); serr == nil && (sr.State == "queued" || sr.State == "running") {
			_, _ = s.cfg.Store.ClaimStageRunTerminal(ctx, sr.ID, "cancelled", "", nil, "cancelled", reason)
			if sr.RunID != "" && !seenRuns[sr.RunID] {
				seenRuns[sr.RunID] = true
				runs = append(runs, sr.RunID)
			}
		}
		wi.ActiveStageRunID = ""
	}
	gates, err := s.cfg.Store.CancelPendingGates(ctx, wi.ID)
	if err != nil {
		return WorkItem{}, nil, nil, err
	}
	if err := s.svcTransition(ctx, &wi, "", StateCancelled, "cancel", wi.CurrentStage, "", "human", actorID, map[string]any{"reason": reason, "cancelled_by": actorID}); err != nil {
		return WorkItem{}, nil, nil, err
	}
	if _, err := s.svcAppendEvent(ctx, wi.ID, "work_item.cancelled", "human", actorID, "", "", "", map[string]any{"reason": reason, "cancelled_by": actorID}); err != nil {
		return WorkItem{}, nil, nil, err
	}
	s.svcAudit(ctx, wi, actorID, "work_item.cancelled", "", "ok", "reason="+reason)
	return wi, runs, gates, nil
}

func (s *Service) onMergeNotification(ctx context.Context, n MergeNotification) error {
	wi, err := s.cfg.Store.Lock(ctx, n.WorkItemID)
	if err != nil {
		return ErrNotFound
	}
	if n.WorkspaceID != "" && wi.WorkspaceID != n.WorkspaceID {
		return ErrNotFound
	}
	if n.FactoryID != "" && wi.FactoryID != n.FactoryID {
		return ErrNotFound
	}
	if wi.State == StateDone {
		return nil
	}
	if wi.State == StateCancelled || wi.State == StateFailed {
		s.svcAudit(ctx, wi, "system", "work_item.completed", "", "failed", "merge_notification_ignored")
		return nil
	}
	if n.MergeCommitSHA != "" {
		wi.Result["merge_commit_sha"] = n.MergeCommitSHA
	}
	if n.PRURL != "" {
		wi.Result["pr_url"] = n.PRURL
	}
	_ = s.cfg.Store.Save(ctx, wi)
	return s.svcComplete(ctx, &wi, "merge_notified", "system", "")
}

func (s *Service) onRunTerminal(ctx context.Context, runID, state, outputText string, outputJSON map[string]any, errCode, errMsg string) error {
	srID := svcStageRunIDForRun(runID)
	if srID == "" {
		return nil
	}
	sr, err := s.cfg.Store.GetStageRun(ctx, srID)
	if err != nil {
		return err
	}
	if sr.State == "completed" || sr.State == "failed" || sr.State == "cancelled" {
		return nil
	}
	terminal := "failed"
	if state == "completed" || strings.EqualFold(state, "DONE") {
		terminal = "completed"
	}
	if strings.EqualFold(state, "cancelled") && errCode == "" {
		errCode = errRunCancelled
	}
	if terminal == "completed" {
		trusted := outputJSON
		var parsed map[string]any
		if env, ok := ParseOutputEnvelope(outputText); ok {
			parsed = env
		} else if onlyTrusted(trusted) {
			summary := outputText
			if len(summary) > 2048 {
				summary = summary[:2048]
			}
			parsed = map[string]any{"summary": summary, "outputs": map[string]any{}, "unstructured": true, "output_parse_error": true}
		} else {
			parsed = trusted
		}
		outputJSON = AttachTrustedVerify(parsed, trusted)
	}
	ignored, ignoredTotal := svcIgnoredInstructions(sr.Kind, outputText)
	if terminal == "completed" {
		// Kept in the event only, so that no later prompt picks it up from here.
		delete(outputJSON, blueprint.IgnoredInstructionsKey)
		if sr.Kind == KindStage {
			if ask := blueprint.ReadNeedsInput(outputJSON); ask != nil {
				// Neither passed nor failed. The verification of unfinished work is
				// left out, or it would count for the stage.
				terminal, errCode, errMsg = "cancelled", errNeedsInput, ""
				outputJSON = map[string]any{blueprint.NeedsInputKey: map[string]any{"question": ask.Question, "done_so_far": ask.DoneSoFar}}
			}
		}
	}
	if len(outputText) > 65536 {
		outputText = outputText[len(outputText)-65536:]
	}
	// Cutting by bytes can split a rune, and Postgres refuses invalid UTF-8:
	// the run would never be recorded as finished.
	outputText = strings.ToValidUTF8(outputText, "")
	errMsg = strings.ToValidUTF8(errMsg, "")
	claimed, err := s.cfg.Store.ClaimStageRunTerminal(ctx, sr.ID, terminal, outputText, outputJSON, errCode, errMsg)
	if err != nil || claimed == nil {
		return err
	}
	if len(ignored) > 0 {
		s.svcReportIgnored(ctx, sr, ignored, ignoredTotal)
	}
	return s.advance(ctx, sr.WorkItemID)
}

func (s *Service) onGateApproval(ctx context.Context, a capability.Approval) error {
	if a.Action != "factory.gate" {
		return nil
	}
	wiID, _ := a.Payload["work_item_id"].(string)
	stageRunID, _ := a.Payload["stage_run_id"].(string)
	gateName, _ := a.Payload["gate"].(string)
	if wiID == "" || stageRunID == "" || gateName == "" {
		return nil
	}
	return s.withWorkItemTx(ctx, func(ctx context.Context) error {
		wi, err := s.cfg.Store.Lock(ctx, wiID)
		if err != nil {
			return err
		}
		if wi.State == StateCancelled || wi.State == StateDone || wi.State == StateFailed {
			return nil
		}
		gd, err := s.cfg.Store.LatestGateDecision(ctx, stageRunID, gateName)
		if err != nil || gd == nil || gd.ApprovalID != a.ID || gd.Decision != DecisionPending {
			return nil
		}
		return s.svcApplyGateApproval(ctx, &wi, *gd, a)
	})
}

func (s *Service) svcApplyGateApproval(ctx context.Context, wi *WorkItem, gd GateDecision, a capability.Approval) error {
	decision := DecisionChangesRequested
	if a.State == capability.ApprovalApproved {
		decision = DecisionApproved
	} else if a.State == capability.ApprovalExpired || (a.State == capability.ApprovalDenied && a.DecisionBy == "system:escalation") {
		decision = DecisionExpired
	}
	claimed, err := s.cfg.Store.ClaimGateDecision(ctx, gd.ID, decision, a.DecisionBy, a.DecisionReason)
	if err != nil || claimed == nil {
		return err
	}
	actorType := "human"
	if a.DecisionBy == "system:escalation" || a.State == capability.ApprovalExpired {
		actorType = "system"
	}
	if _, err := s.svcAppendEvent(ctx, wi.ID, "gate.decided", actorType, a.DecisionBy, gd.StageRunID, gd.ID, gd.EvidenceID, map[string]any{
		"gate_id": gd.ID, "gate": gd.Gate, "stage": gd.Stage, "stage_run_id": gd.StageRunID,
		"approval_id": gd.ApprovalID, "decision": decision, "decision_by": a.DecisionBy, "reason": a.DecisionReason,
	}); err != nil {
		return err
	}
	s.svcAudit(ctx, *wi, a.DecisionBy, "gate.decided", "", "ok", "gate="+gd.Gate+"; decision="+decision)
	if decision != DecisionExpired {
		verb := "Approved"
		if decision != DecisionApproved {
			verb = "Refused"
		}
		s.svcDecided(ctx, *wi, Decision{Key: "gate:" + gd.ID, Text: fmt.Sprintf("%s gate %q of stage %q: %s", verb, gd.Gate, gd.Stage, wi.Title),
			Reasoning: a.DecisionReason, By: a.DecisionBy})
	}
	if decision == DecisionExpired {
		// F16-D6: reissue a new approval, stay awaiting_gate.
		compiled, _, err := s.svcCompile(ctx, *wi)
		if err != nil {
			return err
		}
		st := svcScope(compiled, *wi).Stages[gd.Stage]
		for i := range st.Gates {
			if st.Gates[i].Name == gd.Gate {
				return s.svcOpenGate(ctx, wi, &StageRun{ID: gd.StageRunID, Stage: gd.Stage, Kind: KindStage}, st.Gates[i], gd.Attempt+1, "", "system")
			}
		}
		return nil
	}
	if err := s.svcTransition(ctx, wi, StateAwaitingGate, StateRunning, "gate_decided", gd.Stage, gd.EvidenceID, actorType, a.DecisionBy, map[string]any{
		"gate_id": gd.ID, "gate": gd.Gate, "decision": decision, "reason": a.DecisionReason,
	}); err != nil {
		return err
	}
	return s.advance(ctx, wi.ID)
}

func (s *Service) tick(ctx context.Context) error {
	items, err := s.cfg.Store.TickCandidates(ctx, 50)
	if err != nil {
		return err
	}
	s.svcProbeUnknownQuota(ctx, items)
	for _, wi := range items {
		if err := s.advance(ctx, wi.ID); err != nil {
			// One bad item must not stop the tick batch.
			continue
		}
	}
	return nil
}

// svcResumeForeman asks the foreman where to go after a person stepped in.
func (s *Service) svcResumeForeman(ctx context.Context, wi *WorkItem, c *blueprint.Compiled, snap definition.Snapshot, purpose, actorID string) error {
	sc := svcScope(c, *wi)
	stage := wi.CurrentStage
	if stage == "" {
		stage = purpose
	}
	return s.svcDispatchForeman(ctx, wi, snap, stage, sc.Worker, purpose, svcResumeEdges(sc, wi.CurrentStage), "", "", actorID, 1)
}
