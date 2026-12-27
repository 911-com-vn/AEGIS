package workitem

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/factory/blueprint"
	"github.com/aegis/aegis/internal/factory/definition"
)

// Crockford Base32 alphabet (ULID, no I/L/O/U).
const crockford = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"

func svcNewID(prefix string) (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	buf := make([]byte, 26)
	// 128 bits -> 26 base32 chars (last char carries 2 bits, set 0 for canonical).
	for i := 0; i < 25; i++ {
		var idx int
		bit := i * 5
		for j := 0; j < 5; j++ {
			if bit+j < 128 {
				idx = (idx << 1) | int((b[(bit+j)/8]>>(7-(bit+j)%8))&1)
			} else {
				idx <<= 1
			}
		}
		buf[i] = crockford[idx]
	}
	buf[25] = '0'
	return prefix + string(buf), nil
}

var validSources = map[string]bool{
	"api": true, "mcp": true, "github": true, "linear": true, "slack": true,
	"webhook": true, "automation": true, "cron": true, "self_improvement": true, "benchmark": true,
}

var deliveryOnlySources = map[string]bool{
	"github": true, "linear": true, "slack": true, "webhook": true,
}

var untrustedSourceRefKeys = []string{
	"provider", "repo", "number", "kind", "issue_id", "identifier",
	"team_id", "channel", "thread_ts", "url", "delivery_id",
	"verified_target", "verified_reply_target",
}

var validStages = map[string]bool{
	StateQueued: true, StateRunning: true, StateAwaitingGate: true, StateAwaitingHuman: true,
	StateBlocked: true, StateDone: true, StateCancelled: true, StateFailed: true,
}

func (s *Service) create(ctx context.Context, in CreateInput) (WorkItem, bool, error) {
	if in.FactoryID == "" || strings.TrimSpace(in.Title) == "" || strings.TrimSpace(in.Body) == "" {
		return WorkItem{}, false, ErrInvalidRequest
	}
	if len(in.Title) > 200 || len(in.Body) > 64<<10 {
		return WorkItem{}, false, ErrInvalidRequest
	}
	if in.Source == "" {
		in.Source = "api"
	}
	if !validSources[in.Source] {
		return WorkItem{}, false, ErrInvalidRequest
	}
	if deliveryOnlySources[in.Source] {
		dlvID, _ := in.SourceRef["delivery_id"].(string)
		if !in.VerifiedDelivery || strings.TrimSpace(dlvID) == "" {
			return WorkItem{}, false, ErrInvalidRequest
		}
	}
	if in.SourceRef == nil {
		in.SourceRef = map[string]any{}
	} else {
		// Copy to avoid mutating caller map, and strip external target keys
		// for caller-originated sources (api/mcp) to prevent confused-deputy replies.
		cp := make(map[string]any, len(in.SourceRef))
		for k, v := range in.SourceRef {
			cp[k] = v
		}
		if in.Source == "api" || in.Source == "mcp" {
			for _, k := range untrustedSourceRefKeys {
				delete(cp, k)
			}
		}
		in.SourceRef = cp
	}
	if in.StartStage != "" {
		in.SourceRef["start_stage"] = in.StartStage
	}
	b, err := json.Marshal(in.SourceRef)
	if err != nil || len(b) > 8<<10 {
		return WorkItem{}, false, ErrInvalidRequest
	}
	if s.cfg.Factory == nil || s.cfg.Store == nil {
		return WorkItem{}, false, ErrInvalidRequest
	}
	fac, err := s.cfg.Factory.GetFactory(ctx, in.FactoryID)
	if err != nil {
		return WorkItem{}, false, ErrFactoryNotFound
	}
	if in.WorkspaceID != "" && in.WorkspaceID != fac.WorkspaceID {
		return WorkItem{}, false, ErrFactoryNotFound
	}
	in.WorkspaceID = fac.WorkspaceID

	var snap definition.Snapshot
	if in.DefinitionSnapshotID != "" {
		snap, err = s.cfg.Store.Snapshot(ctx, in.DefinitionSnapshotID)
		if err != nil || snap.FactoryID != fac.ID || snap.WorkspaceID != fac.WorkspaceID {
			return WorkItem{}, false, ErrSnapshotMismatch
		}
	} else {
		if fac.DefinitionID == "" {
			return WorkItem{}, false, ErrSnapshotMismatch
		}
		snap, err = s.cfg.Store.Snapshot(ctx, fac.DefinitionID)
		if err != nil || snap.FactoryID != fac.ID {
			return WorkItem{}, false, ErrSnapshotMismatch
		}
	}
	compiled, err := blueprint.Compile(snap)
	if err != nil {
		return WorkItem{}, false, fmt.Errorf("%w: %v", ErrBlueprintInvalid, err)
	}
	if in.StartStage != "" && !svcStageExists(compiled, in.StartStage) {
		return WorkItem{}, false, ErrUnknownStage
	}

	// F16-Δ14: enforce strict 4-field ticket contract when configured on factory.
	tcCfg := ParseTicketContract(snap)
	var parkQuestion string
	if tcCfg.Mode == "strict" {
		resolved, missing := ValidateStructuredTicket(in.Body, in.Ticket)
		if len(missing) > 0 {
			if tcCfg.OnMissing == "park_human" {
				parkQuestion = formatMissingTicketQuestion(missing)
			} else {
				return WorkItem{}, false, fmt.Errorf("%w: missing %s", ErrTicketContractInvalid, strings.Join(missing, ", "))
			}
		} else {
			in.SourceRef["ticket"] = map[string]any{
				"outcome":     resolved.Outcome,
				"constraints": resolved.Constraints,
				"verify":      resolved.Verify,
				"budget":      resolved.Budget,
			}
		}
	} else if in.Ticket != nil {
		in.SourceRef["ticket"] = map[string]any{
			"outcome":     strings.TrimSpace(in.Ticket.Outcome),
			"constraints": strings.TrimSpace(in.Ticket.Constraints),
			"verify":      strings.TrimSpace(in.Ticket.Verify),
			"budget":      strings.TrimSpace(in.Ticket.Budget),
		}
	}

	limitTenths := int64(in.BudgetUSD * 1000)
	maxTenths := svcDefaultBudgetTenths(snap)
	if maxTenths > 0 && (limitTenths <= 0 || limitTenths > maxTenths) {
		limitTenths = maxTenths // clamp to x-aegis.budget.maxUsdPerTask (F16-F4)
	}
	if limitTenths <= 0 {
		return WorkItem{}, false, ErrBudgetRequired
	}

	wiID, err := svcNewID("wi_")
	if err != nil {
		return WorkItem{}, false, err
	}
	taskID, err := svcNewID("tsk_")
	if err != nil {
		return WorkItem{}, false, err
	}
	now := s.cfg.Now().UTC()
	wi := WorkItem{
		ID:                   wiID,
		FactoryID:            fac.ID,
		WorkspaceID:          fac.WorkspaceID,
		DefinitionSnapshotID: snap.ID,
		Source:               in.Source,
		SourceRef:            in.SourceRef,
		IdempotencyKey:       in.IdempotencyKey,
		Title:                in.Title,
		Body:                 in.Body,
		State:                StateQueued,
		CurrentScope:         []ScopeFrame{},
		BudgetTaskID:         taskID,
		BudgetLimitTenths:    limitTenths,
		Result:               map[string]any{},
		CreatedBy:            in.CreatedBy,
		CreatedAt:            now,
		UpdatedAt:            now,
	}
	created, replay, err := s.cfg.Store.CreateIdempotent(ctx, wi)
	if err != nil {
		return WorkItem{}, false, err
	}
	if replay {
		return created, true, nil
	}
	if s.cfg.Budget != nil {
		s.cfg.Budget.SetLimit(created.BudgetTaskID, int(created.BudgetLimitTenths))
	}
	actorType := in.ActorType
	if actorType == "" {
		actorType = "human"
	}
	if _, err := s.svcAppendEvent(ctx, created.ID, "work_item.created", actorType, in.CreatedBy, "", "", "", map[string]any{
		"factory_id": fac.ID, "definition_snapshot_id": snap.ID, "source": in.Source, "source_ref": in.SourceRef,
	}); err != nil {
		return WorkItem{}, false, err
	}
	s.svcAudit(ctx, created, in.CreatedBy, "work_item.created", "", "ok", "")
	if parkQuestion != "" {
		if err := s.svcAskHuman(ctx, &created, parkQuestion, "", "system"); err != nil {
			return WorkItem{}, false, err
		}
	}
	return created, false, nil
}

func svcStageExists(c *blueprint.Compiled, name string) bool {
	if c == nil {
		return false
	}
	if _, ok := c.Stages[name]; ok {
		return true
	}
	for _, st := range c.Stages {
		if svcStageExists(st.Scope, name) {
			return true
		}
	}
	return false
}

func svcDefaultBudgetTenths(snap definition.Snapshot) int64 {
	tree, _ := definition.Parse(snap.Files)
	if tree == nil || tree.Factory.XAegis == nil {
		return 0
	}
	budget, ok := tree.Factory.XAegis["budget"].(map[string]any)
	if !ok {
		return 0
	}
	v, ok := budget["maxUsdPerTask"].(float64)
	if !ok || v <= 0 {
		return 0
	}
	return int64(v * 1000)
}

func (s *Service) svcAppendEvent(ctx context.Context, wiID, typ, actorType, actorID, stageRunID, gateID, decisionID string, payload map[string]any) (Event, error) {
	if payload == nil {
		payload = map[string]any{}
	}
	ev := Event{
		Type: typ, ActorType: actorType, ActorID: actorID,
		StageRunID: stageRunID, GateID: gateID, DecisionID: decisionID,
		Payload: payload, OccurredAt: s.cfg.Now().UTC(),
	}
	return s.cfg.Store.AppendEvent(WithWorkItemID(ctx, wiID), ev)
}

func (s *Service) svcAudit(ctx context.Context, wi WorkItem, principalID, action, runID, outcome, command string) {
	if s.cfg.Ledger == nil {
		return
	}
	_, _ = s.cfg.Ledger.Append(ctx, audit.Event{
		OccurredAt:  s.cfg.Now().UTC(),
		WorkspaceID: wi.WorkspaceID,
		TaskID:      "wi:" + wi.ID,
		RunID:       runID,
		PrincipalID: principalID,
		Action:      action,
		Outcome:     outcome,
		Command:     command,
	})
}

func (s *Service) svcTransition(ctx context.Context, wi *WorkItem, from, to, reason, stage, decisionID, actorType, actorID string, payload map[string]any) error {
	if from != "" && wi.State != from {
		return fmt.Errorf("stale state %q, expected %q", wi.State, from)
	}
	if payload == nil {
		payload = map[string]any{}
	}
	if from == "" {
		from = wi.State
	}
	payload["from_state"] = from
	payload["to_state"] = to
	payload["reason"] = reason
	if stage != "" {
		payload["stage"] = stage
	}
	if decisionID != "" {
		payload["decision_id"] = decisionID
	}
	wi.State = to
	wi.UpdatedAt = s.cfg.Now().UTC()
	if to == StateDone || to == StateCancelled || to == StateFailed {
		t := wi.UpdatedAt
		wi.TerminalAt = &t
		if wi.ActiveStageRunID != "" {
			DefaultOrchestrationTracker.Record(wi.ID, wi.ActiveStageRunID, to, t)
		}
		if err := s.cfg.Store.ReleaseBranches(ctx, wi.ID); err != nil {
			return err
		}
	}
	if err := s.cfg.Store.Save(ctx, *wi); err != nil {
		return err
	}
	if _, err := s.svcAppendEvent(ctx, wi.ID, "work_item.transition", actorType, actorID, "", "", decisionID, payload); err != nil {
		return err
	}
	s.svcAudit(ctx, *wi, actorID, "work_item.transition", "", "ok", fmt.Sprintf("from=%s; to=%s; reason=%s; evidence=%s", from, to, reason, decisionID))
	if s.cfg.OnTerminal != nil && (to == StateDone || to == StateCancelled || to == StateFailed) {
		s.cfg.OnTerminal(*wi)
	}
	return nil
}

func (s *Service) svcCompile(ctx context.Context, wi WorkItem) (*blueprint.Compiled, definition.Snapshot, error) {
	snap, err := s.cfg.Store.Snapshot(ctx, wi.DefinitionSnapshotID)
	if err != nil {
		return nil, definition.Snapshot{}, err
	}
	if snap.FactoryID != wi.FactoryID || snap.WorkspaceID != wi.WorkspaceID {
		return nil, definition.Snapshot{}, ErrSnapshotMismatch
	}
	c, err := blueprint.Compile(snap)
	if err != nil {
		return nil, definition.Snapshot{}, fmt.Errorf("%w: %v", ErrBlueprintInvalid, err)
	}
	return c, snap, nil
}

func svcEvidenceInputsSHA(parts ...string) string {
	sort.Strings(parts)
	return definition.Hash([]definition.File{{Path: "inputs", Content: strings.Join(parts, "\x00")}})
}

func svcErrorIsCode(err error, code string) bool {
	if err == nil {
		return false
	}
	var ce *blueprint.CompileError
	if errors.As(err, &ce) && ce.Code == code {
		return true
	}
	return strings.Contains(err.Error(), code)
}
