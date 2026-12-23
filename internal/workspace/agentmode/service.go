package agentmode

import (
	"context"
	"time"

	"github.com/aegis/aegis/internal/capability"
	"github.com/aegis/aegis/internal/queue"
)

// Evaluate applies the mode preset to one proposed action. It never allows
// chat/plan to write the worktree and never lets auto bypass destructive
// approval (S4/S7).
func (s *Service) Evaluate(ctx context.Context, req ActionRequest) (Decision, error) {
	preset, ok := Presets()[req.Mode]
	if !ok {
		return Decision{}, ErrInvalidMode
	}
	if req.WorkspaceID == "" || !req.Principal.HasWorkspaceAccess(req.WorkspaceID) {
		return Decision{}, ErrForbidden
	}
	d := Decision{
		Mode: preset.Mode, Profile: preset.Profile, Isolation: preset.Isolation,
		Gate: preset.Gate, BudgetCapTenths: preset.HardBudgetTenths,
	}
	// readonly profiles (chat/plan) can never write repo/DB/worktree.
	if !preset.AllowWorktreeWrite && req.Risk != capability.RiskRead && req.Risk != "" {
		return Decision{}, ErrWorktreeWriteDenied
	}
	if preset.RequirePlanArtifact && !req.HasPlanArtifact {
		return Decision{}, ErrPlanArtifactRequired
	}
	// plan stops at factory.gate waiting for plan approval (readonly, no write).
	if req.Mode == ModePlan {
		d.Allowed = true
		d.Reason = "readonly plan produced; stopped at factory.gate"
		return d, nil
	}
	needsApproval := false
	switch req.Mode {
	case ModeBuild:
		needsApproval = req.Risk == capability.RiskWriteShared || req.Risk == capability.RiskDestructive
	case ModeAuto:
		// auto runs routine writes in an isolated sandbox, but destructive
		// actions ALWAYS require human approval through the Approval Broker.
		needsApproval = req.Risk == capability.RiskDestructive
	}
	if needsApproval {
		if s.cfg.Approvals == nil {
			return Decision{}, ErrApprovalRequired
		}
		id, err := newApprovalID()
		if err != nil {
			return Decision{}, err
		}
		now := s.cfg.Now().UTC()
		action := req.Scope
		if action == "" {
			action = string(req.Risk)
		}
		a := capability.Approval{
			ID: id, TaskID: "tsk_ws_mode:" + req.WorkspaceID,
			PrincipalID: req.Principal.ID, WorkspaceID: req.WorkspaceID,
			Action: "agentmode." + action, RiskClass: req.Risk,
			Payload: map[string]any{"mode": req.Mode, "scope": action},
			State: capability.ApprovalPending, CreatedAt: now,
			ExpiresAt: now.Add(24 * time.Hour),
		}
		if err := s.cfg.Approvals.Create(ctx, a); err != nil {
			return Decision{}, err
		}
		d.RequiresApproval = true
		d.ApprovalID = id
		d.Allowed = false
		d.Reason = "approval_required:" + string(req.Risk)
		return d, nil
	}
	d.Allowed = true
	d.Reason = "allowed"
	return d, nil
}

// PrepareDispatch evaluates the action and, when allowed, builds the
// DispatchTask using the single existing queue.Enqueue contract.
func (s *Service) PrepareDispatch(ctx context.Context, req ActionRequest) (queue.DispatchTask, Decision, error) {
	d, err := s.Evaluate(ctx, req)
	if err != nil {
		return queue.DispatchTask{}, d, err
	}
	if !d.Allowed {
		return queue.DispatchTask{}, d, ErrApprovalRequired
	}
	lane := "slow"
	if !Presets()[req.Mode].AllowWorktreeWrite {
		lane = "fast"
	}
	task := queue.DispatchTask{
		WorkspaceID: req.WorkspaceID, PrincipalID: req.Principal.ID,
		TaskID: "tsk_ws_agentmode:" + req.Mode,
		RunID: "run_ws_agentmode_" + req.Mode + "_" + req.WorkspaceID,
		Lane: lane, Profile: d.Profile, Isolation: d.Isolation,
		EgressBroker: true,
		Context: map[string]any{
			"mode": req.Mode, "gate": d.Gate, "budget_cap_tenths": d.BudgetCapTenths,
		},
	}
	return task, d, nil
}
