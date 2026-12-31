// Package worker implements F17: worker/skill/router resolution, immutable
// worker snapshots per work item, prompt composition and DispatchTask delta.
package worker

import (
	"context"
	"time"

	"github.com/aegis/aegis/internal/factory/definition"
	"github.com/aegis/aegis/internal/factory/workitem"
)

// Engine ids mirror node-daemon/executors/engine_matrix.mjs (R6).
const (
	EngineClaude   = "claude"
	EngineCodex    = "codex"
	EngineAgy      = "agy"
	EngineQoderCLI = "qodercli"
	EngineDeepSeek = "deepseek"
	EngineACP      = "acp"
	EngineMock     = "mock"
	DefaultEngine  = EngineClaude
)

// Isolation tiers (W13).
const (
	IsolationContainer = "container"
	IsolationGVisor    = "gvisor"
	IsolationMicroVM   = "microvm"
)

// Error codes (F17 §11).
const (
	ErrStagePromptMissing        = "E_STAGE_PROMPT_MISSING"
	ErrPromptTooLarge            = "E_PROMPT_TOO_LARGE"
	ErrBudgetExhausted           = "E_BUDGET_EXHAUSTED"
	ErrProfileUnsupported        = "E_PROFILE_UNSUPPORTED"
	ErrEngineNoTools             = "E_ENGINE_NO_TOOLS"
	ErrNoMatchingNode            = "E_NO_MATCHING_NODE"
	ErrSovereignCloudRouteDenied = "E_SOVEREIGN_CLOUD_ROUTE_DENIED"
	ErrBrokerPolicyDenied        = "E_BROKER_POLICY_DENIED"
	ErrSnapshotMissing           = "E_SNAPSHOT_MISSING"
	ErrWorkerUnknown             = "E_WORKER_UNKNOWN"
	ErrRouterTargetInvalid       = "E0524_ROUTER_TARGET"
	ErrRouterRuleInvalid         = "E0526_ROUTER_RULE_INVALID"
	ErrSkillInvalid              = "E0525_SKILL_INVALID"
	ErrHarnessUnsupported        = "E0527_HARNESS_UNSUPPORTED"
	ErrHooksUnsupported          = "E0528_HOOKS_UNSUPPORTED"
	ErrAuthSecretNotForwardable  = "E0529_AUTH_SECRET_NOT_FORWARDABLE"
)

// RuntimeError carries a machine code + message from Prepare.
type RuntimeError struct {
	Code    string
	Message string
}

func (e *RuntimeError) Error() string { return e.Code + ": " + e.Message }

// EffectiveConfig is the resolved x-aegis + OFS worker configuration.
// It never contains secret values.
type EffectiveConfig struct {
	WorkerName     string                               `json:"worker_name"`
	WorkerRole     string                               `json:"worker_role,omitempty"`
	Description    string                               `json:"description,omitempty"`
	Engine         string                               `json:"engine"`
	Model          string                               `json:"model,omitempty"`
	ModelTier      string                               `json:"model_tier,omitempty"`      // W16 effective tier slug
	ModelTierKind  string                               `json:"model_tier_kind,omitempty"` // W16 "local" | "cloud"
	ReasoningLevel string                               `json:"reasoning_level,omitempty"`
	Profile        string                               `json:"profile,omitempty"`
	Isolation      string                               `json:"isolation,omitempty"`
	EgressBroker   bool                                 `json:"egress_broker"`
	Runner         string                               `json:"runner,omitempty"`
	RunnerLabels   []string                             `json:"runner_labels,omitempty"`
	TaskClass      string                               `json:"task_class,omitempty"`
	Complexity     string                               `json:"complexity,omitempty"`
	BudgetMaxUsd   float64                              `json:"budget_max_usd,omitempty"`
	Secrets        []string                             `json:"secrets,omitempty"`
	MCPServers     []string                             `json:"mcp_servers,omitempty"`
	MCPServerDefs  map[string]definition.MCPServerEntry `json:"-"`
	RequiredRepos  []any                                `json:"required_repos,omitempty"`
	Router         string                               `json:"router,omitempty"`
	Instructions   string                               `json:"-"`
}

// Skill is one discovered SKILL.md.
type Skill struct {
	Name        string `json:"name"`
	Scope       string `json:"scope"` // "shared" | "worker"
	SHA256      string `json:"sha256"`
	Description string `json:"description"`
	Body        string `json:"body"`
}

// RouterDecision is recorded in worker_invocations.router_decision.
type RouterDecision struct {
	Router    string         `json:"router"`
	Via       string         `json:"via"` // "rule" | "complexity" | "default"
	RuleIndex int            `json:"rule_index,omitempty"`
	Matched   map[string]any `json:"matched,omitempty"`
	Requested map[string]any `json:"requested,omitempty"`
	Resolved  map[string]any `json:"resolved,omitempty"`
}

// WorkerSnapshot is one immutable per work item × worker snapshot.
type WorkerSnapshot struct {
	ID             string          `json:"id"`
	WorkItemID     string          `json:"work_item_id"`
	FactoryID      string          `json:"factory_id"`
	DefinitionID   string          `json:"definition_id"`
	WorkerName     string          `json:"worker_name"`
	WorkerRole     string          `json:"worker_role"`
	Engine         string          `json:"engine"`
	Model          string          `json:"model,omitempty"`
	Profile        string          `json:"profile,omitempty"`
	Router         string          `json:"router,omitempty"`
	SnapshotSHA256 string          `json:"snapshot_sha256"`
	Effective      EffectiveConfig `json:"effective"`
	Instructions   string          `json:"instructions"`
	Skills         []Skill         `json:"skills"`
	CreatedAt      time.Time       `json:"created_at"`
}

// WorkerInvocation records one dispatched invocation (winv_<ULID>).
type WorkerInvocation struct {
	ID               string          `json:"id"`
	WorkItemID       string          `json:"work_item_id"`
	StageRunID       string          `json:"stage_run_id,omitempty"`
	WorkerSnapshotID string          `json:"worker_snapshot_id"`
	WorkerName       string          `json:"worker_name"`
	Stage            string          `json:"stage,omitempty"`
	Attempt          int             `json:"attempt"`
	RunID            string          `json:"run_id"`
	TaskID           string          `json:"task_id"`
	State            string          `json:"state"`
	Engine           string          `json:"engine"`
	Model            string          `json:"model,omitempty"`
	ReasoningLevel   string          `json:"reasoning_level,omitempty"`
	Profile          string          `json:"profile,omitempty"`
	Isolation        string          `json:"isolation"`
	WorkloadJTI      string          `json:"workload_jti,omitempty"`
	Router           string          `json:"router,omitempty"`
	RouterDecision   *RouterDecision `json:"router_decision,omitempty"`
	PromptSHA256     string          `json:"prompt_sha256"`
	PromptTokensEst  int             `json:"prompt_tokens_est"`
	SkillNames       []string        `json:"skill_names"`
	BudgetCapTenths  int64           `json:"budget_cap_tenths,omitempty"`
	ErrorCode        string          `json:"error_code,omitempty"`
	Error            string          `json:"error,omitempty"`
	StartedAt        *time.Time      `json:"started_at,omitempty"`
	FinishedAt       *time.Time      `json:"finished_at,omitempty"`
	CreatedAt        time.Time       `json:"created_at"`
}

// Store is the persistence surface for F17 (implemented by PostgresStore).
type Store interface {
	UpsertSnapshot(ctx context.Context, s WorkerSnapshot) (WorkerSnapshot, error)
	GetSnapshot(ctx context.Context, workItemID, workerName string) (WorkerSnapshot, error)
	ListSnapshots(ctx context.Context, workItemID string) ([]WorkerSnapshot, error)
	CreateInvocation(ctx context.Context, inv WorkerInvocation) (WorkerInvocation, error)
	GetInvocation(ctx context.Context, runID string) (WorkerInvocation, error)
	MarkInvocation(ctx context.Context, runID, state, errCode, errMsg string) error
}

// Service satisfies workitem.WorkerResolver (F16 seam).
var _ workitem.WorkerResolver = (*Service)(nil)

// Service holds F17 dependencies.
type Service struct {
	Store         Store
	Definitions   workitem.DefinitionReader
	Budget        workitem.TaskBudget
	WorkspaceMode string // "sovereign" | "hybrid" | "cloud"
	// SovereignLocalModels is a deployment-trusted allowlist of model ids
	// permitted on sovereign workspaces (W15). When non-empty, a resolved
	// model outside this list is rejected regardless of the tier declared by
	// the definition; empty means no server-side registry was supplied.
	SovereignLocalModels map[string]bool
	// ModelTiers is the W16 semantic tier registry (AEGIS_MODEL_TIERS). When nil,
	// Prepare / ResolveRouter load it from the environment on each resolution.
	ModelTiers      *ModelTierRegistry
	MaxPromptTokens int // default 12000 (AEGIS_FACTORY_PROMPT_MAX_TOKENS)
	// WorkloadTokenIssuer mints the short-lived JWT when egressBroker.enabled (W14).
	WorkloadTokenIssuer func(runID, workspaceID, principalID, worker string) (token, jti string, err error)
	// PromptClassifier optionally classifies prompt complexity (easy|medium|hard)
	// when a router or stage has no explicit complexity label. Never invoked on
	// sovereign workspaces.
	PromptClassifier PromptClassifier
	Now              func() time.Time
}

// Config is a convenience alias used by gateway wiring.
type Config = Service
