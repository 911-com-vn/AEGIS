// Package agentmode implements the 4 F21 Agent Mode Presets (R35 / F21-D4).
//
// chat/plan are strictly readonly and cannot write the worktree; plan stops at
// a gate with a required plan artifact; build uses Profile B + Approval Broker
// for write.shared/destructive; auto uses Profile B isolated sandbox with a
// hard budget cap and STILL requires human approval for destructive actions
// (S4/S7).
package agentmode

import (
	"context"
	"errors"
	"time"

	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/capability"
)

const (
	ModeChat  = "chat"
	ModePlan  = "plan"
	ModeBuild = "build"
	ModeAuto  = "auto"

	ProfileReadonly = "readonly"
	ProfileB        = "profile_b"
	IsolationSandbox = "sandbox"
	GatePlan        = "factory.gate"
)

var (
	ErrInvalidMode          = errors.New("agentmode.invalid_mode")
	ErrWorktreeWriteDenied  = errors.New("agentmode.worktree_write_denied")
	ErrPlanArtifactRequired = errors.New("agentmode.plan_artifact_required")
	ErrApprovalRequired     = errors.New("agentmode.approval_required")
	ErrForbidden            = errors.New("agentmode.forbidden")
)

// Preset is the immutable policy bundle for one mode.
type Preset struct {
	Mode               string `json:"mode"`
	Profile            string `json:"profile"`
	Isolation          string `json:"isolation,omitempty"`
	AllowWorktreeWrite bool   `json:"allow_worktree_write"`
	RequirePlanArtifact bool  `json:"require_plan_artifact"`
	Gate               string `json:"gate,omitempty"`
	HardBudgetTenths   int    `json:"hard_budget_tenths,omitempty"`
}

// Presets returns the four canonical presets (§3).
func Presets() map[string]Preset {
	return map[string]Preset{
		ModeChat: {
			Mode: ModeChat, Profile: ProfileReadonly,
			AllowWorktreeWrite: false, HardBudgetTenths: 50,
		},
		ModePlan: {
			Mode: ModePlan, Profile: ProfileReadonly,
			AllowWorktreeWrite: false, RequirePlanArtifact: true,
			Gate: GatePlan, HardBudgetTenths: 100,
		},
		ModeBuild: {
			Mode: ModeBuild, Profile: ProfileB,
			AllowWorktreeWrite: true, HardBudgetTenths: 500,
		},
		ModeAuto: {
			Mode: ModeAuto, Profile: ProfileB, Isolation: IsolationSandbox,
			AllowWorktreeWrite: true, HardBudgetTenths: 500,
		},
	}
}

// ActionRequest is one proposed action under a mode preset.
type ActionRequest struct {
	Mode            string
	Principal       auth.Principal
	WorkspaceID     string
	Risk            capability.RiskClass
	Scope           string
	HasPlanArtifact bool
}

// Decision is the evaluated policy outcome.
type Decision struct {
	Allowed           bool   `json:"allowed"`
	Mode              string `json:"mode"`
	Profile           string `json:"profile"`
	Isolation         string `json:"isolation,omitempty"`
	RequiresApproval  bool   `json:"requires_approval"`
	ApprovalID        string `json:"approval_id,omitempty"`
	Gate              string `json:"gate,omitempty"`
	BudgetCapTenths   int    `json:"budget_cap_tenths"`
	Reason            string `json:"reason,omitempty"`
}

// ApprovalBroker is the F5 approval broker create/get surface.
type ApprovalBroker interface {
	Create(ctx context.Context, a capability.Approval) error
	Get(ctx context.Context, id string) (capability.Approval, error)
}

// Config wires Service to the approval broker, budget and dispatch queue.
type Config struct {
	Approvals ApprovalBroker
	Now       func() time.Time
}

// Service evaluates mode presets and prepares dispatches.
type Service struct{ cfg Config }

func NewService(cfg Config) *Service {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &Service{cfg: cfg}
}
