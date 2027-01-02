package workitem

import (
	"context"
	"errors"
	"time"

	"github.com/aegis/aegis/internal/capability"
	"github.com/aegis/aegis/internal/decision"
	"github.com/aegis/aegis/internal/factory/blueprint"
	"github.com/aegis/aegis/internal/factory/definition"
)

// Sentinel errors mapped to machine codes by the HTTP/MCP layers.
var (
	ErrNotFound          = errors.New("work_item_not_found")
	ErrFactoryNotFound   = errors.New("factory_not_found")
	ErrInvalidRequest    = errors.New("invalid_request")
	ErrBudgetRequired    = errors.New("budget_required")
	ErrBudgetNotIncrease = errors.New("budget_not_increase")
	ErrSnapshotMismatch  = errors.New("definition_snapshot_mismatch")
	ErrUnknownStage      = errors.New("unknown_stage")
	ErrBlueprintInvalid  = errors.New("blueprint_invalid")
	ErrWorkItemClosed    = errors.New("work_item_closed")
	ErrWorkItemTerminal  = errors.New("work_item_terminal")
	ErrWorkItemBusy      = errors.New("work_item_busy")
	ErrGatePending       = errors.New("gate_pending")
	ErrInvalidForeman    = errors.New("foreman_decision_invalid")
)

// WorkerResolver is the F17 seam. F16 falls back to the worker body in the
// pinned snapshot when nil (design §5.3c).
type WorkerResolver interface {
	Prepare(ctx context.Context, req StageRequest) (PreparedInvocation, error)
}

type StageRequest struct {
	WorkItem   WorkItem
	Snapshot   definition.Snapshot
	StageName  string
	StageSpec  blueprint.StageSpec
	Attempt    int
	TaskClass  string
	Context    map[string]any
	// F17 optional fields (zero-safe when F16 caller does not set them).
	StageRunID string
	RunID      string
	ModelHint  string
	Grounding  string
	// Kind is KindForemanTurn when the prompt is the foreman's own: it holds the
	// work item and asks for a decision. Anything else needs both added.
	Kind string
}

type PreparedInvocation struct {
	Prompt             string
	PromptSHA256       string
	Engine             string
	Model              string
	ReasoningLevel     string
	Profile            string
	SessionID          string
	RunnerLabels       []string
	Isolation          string
	EgressBroker       bool
	WorkloadToken      string
	WorkerInvocationID string
	BudgetCapTenths    int64
	RouterDecision     map[string]any
	MCPServers         map[string]any
}

// ReplySink delivers copies of foreman messages to the originating source
// thread (F19). Best-effort: errors are logged, never fail the work item.
type ReplySink interface {
	Send(ctx context.Context, r Reply) error
}

type Reply struct {
	WorkItemID string
	SourceRef  map[string]any
	Kind       string
	Body       string
	Refs       map[string]any
}

// Config wires the F16 Service to existing AEGIS subsystems.
type Config struct {
	Store          Store
	Factory        FactoryReader
	Enqueuer       Enqueuer
	Budget         TaskBudget
	Approvals      ApprovalCreator
	Ledger         AuditAppender
	Resolver       WorkerResolver
	MCPResolver    func(ctx context.Context, engine, workerName string, factoryDefs map[string]any) map[string]any
	ReplySink      ReplySink
	RunRecorder    func(runID, taskID, workspaceID, lane, promptPreview, startedBy string)
	// CancelRun, when set, stops the agent of a run the service gave up on.
	CancelRun func(ctx context.Context, workspaceID, runID string) error
	// OnTerminal, when set, is told about each item that reached a final state.
	OnTerminal func(wi WorkItem)
	// Grounding, when set, retrieves workspace knowledge snippets for stage prompts (L12).
	// Must fail-open and return "" when unconfigured or timed out.
	Grounding func(ctx context.Context, workspaceID, query string) string
	// Hold, when set, says why a factory may not start an agent now, or "".
	Hold func(ctx context.Context, factoryID string) string
	// RunsAs, when set, names the account that unattended work runs as, or "".
	RunsAs func(ctx context.Context, factoryID, automationID string) (string, error)
	// PrincipalBlocked, when set, says why no work may run for a principal, or "".
	PrincipalBlocked func(ctx context.Context, principalID string) (string, error)
	// Quota, when set, remembers which engines are out of quota, and work waits
	// for them. Without it such a run fails like any other.
	Quota EngineQuota
	// QuotaProbe, when set, performs a lightweight check every quotaLookEvery
	// (10m) while an engine is deferred with reset_known=false. Returning true
	// clears the workspace cooldown so waiting items resume immediately.
	QuotaProbe func(ctx context.Context, workspaceID, engine string) bool
	// Publish, when set, takes over the change of a finished item of a factory
	// that publishes. It runs in the transaction of the item.
	Publish func(ctx context.Context, p Publication) error
	// Lessons, when set, returns what the factory learned that fits this run.
	// counted is true when the harness checks the work of the run.
	Lessons func(ctx context.Context, wi WorkItem, stageRunID string, counted bool) string
	// Memory, when set, returns the approved notes of the workspace and factory.
	// blind is true for an independent review.
	Memory func(ctx context.Context, wi WorkItem, blind bool) string
	// Decisions, when set, returns what was decided before that fits a work item,
	// fenced for a prompt.
	Decisions func(ctx context.Context, wi WorkItem) string
	// SessionHistory, when set, returns what earlier runs of an agent session did,
	// oldest first and fenced for a prompt. The node uses it only when the engine
	// cannot open the session itself.
	SessionHistory func(ctx context.Context, workspaceID string, earlier []StageRun) string
	// OnDecision, when set, writes down what was decided about a work item. It
	// may run in the transaction of the item, and more than once per decision.
	OnDecision func(ctx context.Context, wi WorkItem, d Decision)
	// Documents, when set, returns passages of the workspace's documents that
	// fit a task, fenced for a prompt. A benchmark goes without.
	Documents func(ctx context.Context, workspaceID, task string) string
	// Playbooks, when set, returns the guidance that people wrote for this
	// factory. A benchmark goes without: it measures the definition alone.
	Playbooks func(ctx context.Context, wi WorkItem) string
	// OnBlocked, when set, is told about each item that stopped and needs a
	// person. It runs in the transaction of the item.
	OnBlocked func(ctx context.Context, wi WorkItem, reason string)
	// SpendCapExceeded, when set, acts as Loop Brake #3 before launching a retry.
	SpendCapExceeded func(ctx context.Context, wi WorkItem) (bool, error)
	// RecordRiskAssessment, when set, persists daemon-trusted _verify risk sorter
	// results into factory_risk_assessments upon stage completion.
	RecordRiskAssessment func(ctx context.Context, wi WorkItem, sr StageRun, verify map[string]any)
	// DecisionClient, when enabled, runs fast calibrated Gemini Decision 2 checks
	// (~150ms, zero output tokens) for verify-failure triage and PR card rubrics.
	DecisionClient *decision.Client
	GateTTLSeconds int64         // default 86400 (AEGIS_GATE_TTL_SECONDS)
	StageTimeout   time.Duration // default 2h (AEGIS_STAGE_TIMEOUT)
	Now            func() time.Time
}

// Service is the single write path for work item state (F16-D1).
type Service struct {
	cfg Config
}

func NewService(cfg Config) *Service {
	if cfg.GateTTLSeconds <= 0 {
		cfg.GateTTLSeconds = 86400
	}
	if cfg.StageTimeout <= 0 {
		cfg.StageTimeout = 2 * time.Hour
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &Service{cfg: cfg}
}

func (s *Service) Store() Store { return s.cfg.Store }

// SetResolver attaches the F17 worker resolver after Service construction.
func (s *Service) SetResolver(r WorkerResolver) { s.cfg.Resolver = r }

// SetMCPResolver attaches the Gateway SSOT + ACL MCP merger after Service construction.
func (s *Service) SetMCPResolver(fn func(ctx context.Context, engine, workerName string, factoryDefs map[string]any) map[string]any) {
	s.cfg.MCPResolver = fn
}

// GetFactory resolves factory workspace ownership for route authorization.
func (s *Service) GetFactory(ctx context.Context, factoryID string) (definition.Factory, error) {
	if s.cfg.Factory == nil {
		return definition.Factory{}, ErrFactoryNotFound
	}
	return s.cfg.Factory.GetFactory(ctx, factoryID)
}

// Create pins a snapshot, sets the budget limit once, emits work_item.created.
// The bool return is true for an idempotent replay (no event/audit).
func (s *Service) Create(ctx context.Context, in CreateInput) (WorkItem, bool, error) {
	return s.create(ctx, in)
}

func (s *Service) Get(ctx context.Context, id string) (WorkItem, error) {
	return s.cfg.Store.Get(ctx, id)
}

func (s *Service) List(ctx context.Context, factoryID, state, source, cursor string, limit int) ([]WorkItem, string, error) {
	return s.cfg.Store.List(ctx, factoryID, state, source, cursor, limit)
}

func (s *Service) Events(ctx context.Context, id string, afterSeq int64, limit int, typ string) ([]Event, int64, error) {
	return s.cfg.Store.ListEvents(ctx, id, afterSeq, limit, typ)
}

func (s *Service) Messages(ctx context.Context, id string, afterID int64, limit int) ([]Message, error) {
	return s.cfg.Store.ListMessages(ctx, id, afterID, limit)
}

// Followup records a conversation message and applies the §7.3 state effects.
func (s *Service) Followup(ctx context.Context, id, body, replyToMessageID string, budgetUSD float64, actorType, actorID string) (Message, WorkItem, error) {
	return s.followup(ctx, id, body, replyToMessageID, budgetUSD, actorType, actorID)
}

// HandBack is the Factory MCP hand-back seam (§8).
func (s *Service) HandBack(ctx context.Context, id, note, branch, prURL, headSHA, actorID string) (WorkItem, int64, int64, error) {
	return s.handBack(ctx, id, note, branch, prURL, headSHA, actorID)
}

// Cancel stops the work item, cancels its active run and pending gates.
func (s *Service) Cancel(ctx context.Context, id, reason, actorID string) (WorkItem, []string, []string, error) {
	return s.cancel(ctx, id, reason, actorID)
}

// OnMergeNotification is the F19 merge seam (§7.5).
func (s *Service) OnMergeNotification(ctx context.Context, n MergeNotification) error {
	return s.onMergeNotification(ctx, n)
}

// Advance drives one locked work item from its persisted state (hook + tick).
func (s *Service) Advance(ctx context.Context, id string) error {
	return s.advance(ctx, id)
}

// OnRunTerminal claims one terminal dispatch result and advances the item.
func (s *Service) OnRunTerminal(ctx context.Context, runID, state, outputText string, outputJSON map[string]any, errCode, errMsg string) error {
	return s.onRunTerminal(ctx, runID, state, outputText, outputJSON, errCode, errMsg)
}

// OnGateApproval is the ApprovalDeps.GateHook invoked after an approval decision
// is persisted by the F5 broker (design §6).
func (s *Service) OnGateApproval(ctx context.Context, a capability.Approval) error {
	return s.onGateApproval(ctx, a)
}

// Tick reconciles active work items (queued/running/awaiting_gate/blocked),
// polls pending gate approvals and handles stage timeouts (§9).
func (s *Service) Tick(ctx context.Context) error {
	return s.tick(ctx)
}
