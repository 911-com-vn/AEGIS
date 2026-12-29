// Package workitem implements F16: Work Item aggregate, state machine,
// blueprint-driven driver, gates via the F5 approval broker and evidence.
package workitem

import (
	"context"
	"time"

	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/capability"
	"github.com/aegis/aegis/internal/factory/definition"
	"github.com/aegis/aegis/internal/queue"
)

// Canonical work item states (design §3).
const (
	StateQueued        = "queued"
	StateRunning       = "running"
	StateAwaitingGate  = "awaiting_gate"
	StateAwaitingHuman = "awaiting_human"
	StateBlocked       = "blocked"
	StateDone          = "done"
	StateCancelled     = "cancelled"
	StateFailed        = "failed"
)

// Stage run / gate / evidence kinds.
const (
	KindStage       = "stage"
	KindForemanTurn = "foreman_turn"

	PurposeEntry      = "entry"
	PurposeGateWhen   = "gate_when"
	PurposeTransition = "transition"
	PurposeFollowup   = "followup"
	PurposeHandBack   = "hand_back"

	EvidenceEntry       = "entry"
	EvidenceGateWhen    = "gate_when"
	EvidenceTransition  = "transition"
	MethodDeterministic = "deterministic"
	MethodForeman       = "foreman"
	MethodData          = "data"

	DecisionPending          = "pending"
	DecisionApproved         = "approved"
	DecisionChangesRequested = "changes_requested"
	DecisionExpired          = "expired"
	DecisionCancelled        = "cancelled"
	DecisionNotOpened        = "not_opened"
)

// WorkItem is the aggregate root pinned to one immutable F15 snapshot.
type WorkItem struct {
	ID                   string         `json:"id"`
	FactoryID            string         `json:"factory_id"`
	WorkspaceID          string         `json:"workspace_id"`
	DefinitionSnapshotID string         `json:"definition_snapshot_id"`
	Source               string         `json:"source"`
	SourceRef            map[string]any `json:"source_ref"`
	IdempotencyKey       string         `json:"idempotency_key,omitempty"`
	Title                string         `json:"title"`
	Body                 string         `json:"body"`
	State                string         `json:"state"`
	CurrentStage         string         `json:"current_stage,omitempty"`
	CurrentScope         []ScopeFrame   `json:"current_scope"`
	StateVersion         int64          `json:"state_version"`
	ActiveStageRunID     string         `json:"active_stage_run_id,omitempty"`
	BudgetTaskID         string         `json:"budget_task_id"`
	BudgetLimitTenths    int64          `json:"budget_limit_tenths"`
	Result               map[string]any `json:"result"`
	CreatedBy            string         `json:"created_by"`
	CreatedAt            time.Time      `json:"created_at"`
	UpdatedAt            time.Time      `json:"updated_at"`
	TerminalAt           *time.Time     `json:"terminal_at,omitempty"`
}

// ScopeFrame records one inline nested blueprint scope on the path root→parent.
type ScopeFrame struct {
	Group  string `json:"group"`
	Worker string `json:"worker"`
}

// CurrentScopeNames returns the group names along the current scope path.
func (w WorkItem) CurrentScopeNames() []string {
	out := make([]string, 0, len(w.CurrentScope))
	for _, f := range w.CurrentScope {
		out = append(out, f.Group)
	}
	return out
}

// StageRun is one dispatched run (leaf stage or foreman turn). Every StageRun
// carries a run_id from the existing run system (F16-L1).
type StageRun struct {
	ID         string `json:"id"`
	WorkItemID string `json:"work_item_id"`
	Stage      string `json:"stage"`
	Kind       string `json:"kind"`
	// SubjectStageRunID is the stage run a foreman turn is judging.
	SubjectStageRunID string         `json:"subject_stage_run_id,omitempty"`
	Branch            string         `json:"branch,omitempty"`
	Purpose           string         `json:"purpose,omitempty"`
	Worker            string         `json:"worker"`
	Attempt           int            `json:"attempt"`
	RunID             string         `json:"run_id"`
	TaskID            string         `json:"task_id"`
	Lane              string         `json:"lane"`
	SessionKey        string         `json:"session_key,omitempty"`
	State             string         `json:"state"`
	PromptSHA256      string         `json:"prompt_sha256,omitempty"`
	StartedAt         *time.Time     `json:"started_at,omitempty"`
	EndedAt           *time.Time     `json:"ended_at,omitempty"`
	OutputJSON        map[string]any `json:"output_json,omitempty"`
	OutputText        string         `json:"output_text,omitempty"`
	ErrorCode          string         `json:"error_code,omitempty"`
	ErrorMessage       string         `json:"error_message,omitempty"`
	FailureFingerprint string         `json:"failure_fingerprint,omitempty"`
	FailureTail        string         `json:"failure_tail,omitempty"`
	BrakeReason        string         `json:"brake_reason,omitempty"`
	ContextMode        string         `json:"context_mode,omitempty"` // "blind_review": the agent must not see earlier reasoning
	CreatedAt          time.Time      `json:"created_at"`
}

// Event is one row of the canonical work item timeline.
type Event struct {
	Seq        int64          `json:"seq"`
	Type       string         `json:"type"`
	ActorType  string         `json:"actor_type"`
	ActorID    string         `json:"actor_id"`
	StageRunID string         `json:"stage_run_id,omitempty"`
	GateID     string         `json:"gate_id,omitempty"`
	DecisionID string         `json:"decision_id,omitempty"`
	Payload    map[string]any `json:"payload"`
	OccurredAt time.Time      `json:"occurred_at"`
}

// Message is one entry in the foreman conversation.
type Message struct {
	ID          int64     `json:"id"`
	WorkItemID  string    `json:"work_item_id"`
	Role        string    `json:"role"`
	ActorType   string    `json:"actor_type"`
	ActorID     string    `json:"actor_id"`
	MessageKind string    `json:"message_kind"`
	Body        string    `json:"body"`
	RefKind     string    `json:"ref_kind,omitempty"`
	RefID       string    `json:"ref_id,omitempty"`
	RunID       string    `json:"run_id,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
}

// GateDecision records one gate opening/decision attempt for a stage run.
type GateDecision struct {
	ID         string     `json:"id"`
	WorkItemID string     `json:"work_item_id"`
	StageRunID string     `json:"stage_run_id"`
	Stage      string     `json:"stage"`
	Gate       string     `json:"gate"`
	Attempt    int        `json:"attempt"`
	ApprovalID string     `json:"approval_id,omitempty"`
	Decision   string     `json:"decision"`
	Prompt     string     `json:"prompt"`
	Outputs    string     `json:"outputs"`
	WhenText   string     `json:"when_text,omitempty"`
	EvidenceID string     `json:"evidence_id,omitempty"`
	OpenedBy   string     `json:"opened_by"`
	OpenedAt   time.Time  `json:"opened_at"`
	DecidedBy  string     `json:"decided_by,omitempty"`
	DecidedAt  *time.Time `json:"decided_at,omitempty"`
	Reason     string     `json:"reason,omitempty"`
}

// Evidence is a first-class decision record (dev_<ulid>, design §5.5).
type Evidence struct {
	ID           string           `json:"id"`
	WorkItemID   string           `json:"work_item_id"`
	EventID      int64            `json:"event_id,omitempty"`
	Kind         string           `json:"kind"`
	Method       string           `json:"method"`
	Stage        string           `json:"stage,omitempty"`
	Candidates   []map[string]any `json:"candidates"`
	Chosen       map[string]any   `json:"chosen"`
	Rationale    string           `json:"rationale"`
	Confidence   *float64         `json:"confidence,omitempty"`
	InputsSHA256 string           `json:"inputs_sha256"`
	JudgeRunID   string           `json:"judge_run_id,omitempty"`
	Worker       string           `json:"worker,omitempty"`
	Model        string           `json:"model,omitempty"`
	CreatedAt    time.Time        `json:"created_at"`
}

// MergeNotification is the F19 seam (design §7.5).
type MergeNotification struct {
	WorkItemID     string `json:"work_item_id"`
	WorkspaceID    string `json:"workspace_id,omitempty"`
	FactoryID      string `json:"factory_id,omitempty"`
	Repo           string `json:"repo,omitempty"`
	PRURL          string `json:"pr_url,omitempty"`
	PRNumber       int    `json:"pr_number,omitempty"`
	MergeCommitSHA string `json:"merge_commit_sha,omitempty"`
}

// CreateInput is the input to Service.Create.
type CreateInput struct {
	FactoryID            string         `json:"factory_id"`
	WorkspaceID          string         `json:"workspace_id"`
	DefinitionSnapshotID string         `json:"definition_snapshot_id,omitempty"`
	Source               string         `json:"source,omitempty"`
	SourceRef            map[string]any `json:"source_ref,omitempty"`
	IdempotencyKey       string         `json:"idempotency_key,omitempty"`
	Title                string            `json:"title"`
	Body                 string            `json:"body"`
	Ticket               *StructuredTicket `json:"ticket,omitempty"`
	StartStage           string            `json:"start_stage,omitempty"`
	BudgetUSD            float64        `json:"budget_usd,omitempty"`
	CreatedBy            string         `json:"created_by"`
	ActorType            string         `json:"actor_type,omitempty"`
	// VerifiedDelivery is server-internal (never JSON-decoded) and marks work
	// items originated from a signature-verified webhook delivery (F19-F1).
	VerifiedDelivery bool `json:"-"`
}

// DefinitionReader is the narrow F15 surface consumed by F16 (D7).
type DefinitionReader interface {
	Snapshot(ctx context.Context, fdefID string) (definition.Snapshot, error)
	ActiveDefinition(ctx context.Context, factoryID string) (definition.Snapshot, error)
}

// FactoryReader resolves factory workspace ownership for definitions.
type FactoryReader interface {
	GetFactory(ctx context.Context, factoryID string) (definition.Factory, error)
}

// Store is the persistence surface implemented by PostgresStore and fakes.
type Store interface {
	DefinitionReader

	CreateIdempotent(ctx context.Context, wi WorkItem) (WorkItem, bool, error)
	Get(ctx context.Context, id string) (WorkItem, error)
	List(ctx context.Context, factoryID, state, source, cursor string, limit int) ([]WorkItem, string, error)
	Lock(ctx context.Context, id string) (WorkItem, error)
	Save(ctx context.Context, wi WorkItem) error

	CreateStageRun(ctx context.Context, sr StageRun) error
	GetStageRun(ctx context.Context, id string) (StageRun, error)
	ActiveStageRun(ctx context.Context, wiID string) (*StageRun, error)
	ClaimStageRunTerminal(ctx context.Context, id, state, outputText string, outputJSON map[string]any, errCode, errMsg string) (*StageRun, error)
	StageRunCount(ctx context.Context, wiID string) (int, error)
	// MarkStageRunRunning records that a queued run was sent to the queue. A
	// run that already finished is left alone.
	MarkStageRunRunning(ctx context.Context, id string) error
	// ListStageRuns returns every run of the work item, oldest first.
	ListStageRuns(ctx context.Context, wiID string) ([]StageRun, error)
	// ClaimBranch reserves a repo branch for one work item until ReleaseBranches.
	ClaimBranch(ctx context.Context, repo, branch, wiID string) error
	ReleaseBranches(ctx context.Context, wiID string) error

	AppendEvent(ctx context.Context, ev Event) (Event, error)
	ListEvents(ctx context.Context, wiID string, afterSeq int64, limit int, typ string) ([]Event, int64, error)

	AppendMessage(ctx context.Context, m Message) (Message, error)
	ListMessages(ctx context.Context, wiID string, afterID int64, limit int) ([]Message, error)

	CreateGateDecision(ctx context.Context, gd GateDecision) (GateDecision, error)
	GetGateDecision(ctx context.Context, id string) (GateDecision, error)
	LatestGateDecision(ctx context.Context, stageRunID, gate string) (*GateDecision, error)
	ClaimGateDecision(ctx context.Context, id, decision, decidedBy, reason string) (*GateDecision, error)
	OpenGates(ctx context.Context, wiID string) ([]GateDecision, error)

	CreateEvidence(ctx context.Context, e Evidence) (Evidence, error)
	GetEvidence(ctx context.Context, id string) (Evidence, error)

	CancelPendingGates(ctx context.Context, wiID string) ([]string, error)
	TickCandidates(ctx context.Context, limit int) ([]WorkItem, error)
}

// ApprovalCreator is the F5 approval broker create surface (no HTTP loopback).
type ApprovalCreator interface {
	Create(ctx context.Context, a capability.Approval) error
	Get(ctx context.Context, id string) (capability.Approval, error)
}

// TaskBudget is the subset of internal/budget.TaskBudget used by F16.
type TaskBudget interface {
	SetLimit(taskID string, limit int)
	Spent(taskID string) int
}

// AuditAppender is the subset of audit.Ledger used for business events.
type AuditAppender interface {
	Append(ctx context.Context, ev audit.Event) (int64, error)
}

// Enqueuer aliases the single existing dispatch path (F16-L1).
type Enqueuer = queue.Enqueuer
