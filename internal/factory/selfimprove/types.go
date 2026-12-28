package selfimprove

import (
	"context"
	"errors"
	"time"

	"github.com/aegis/aegis/internal/capability"
	"github.com/aegis/aegis/internal/factory/definition"
	"github.com/aegis/aegis/internal/queue"
)

var (
	ErrNotFound       = errors.New("self_improvement.not_found")
	ErrActiveProposal = errors.New("self_improvement.active_proposal_exists")
	ErrInvalidState   = errors.New("self_improvement.invalid_state")
)

// Proposal mirrors improvement_proposals (0021).
type Proposal struct {
	ID                 string             `json:"id"`
	WorkspaceID        string             `json:"workspace_id"`
	FactoryID          string             `json:"factory_id"`
	WorkerSlug         string             `json:"worker_slug"`
	Target             string             `json:"target"`
	Mode               string             `json:"mode"`
	Trigger            string             `json:"trigger"`
	Status             string             `json:"status"`
	Title              string             `json:"title"`
	SummaryMD          string             `json:"summary_md"`
	ProposalMD         string             `json:"proposal_md,omitempty"`
	DiffPatch          string             `json:"diff_patch,omitempty"`
	FilesChanged       []string           `json:"files_changed"`
	HarnessComponents  []HarnessComponent `json:"harness_components"`
	BenchmarkRunID     string             `json:"benchmark_run_id,omitempty"`
	EvalSummary        *EvalSummary       `json:"eval_summary,omitempty"`
	RegressionSection  string             `json:"regression_section"`
	FailureCount       int                `json:"failure_count"`
	RunID              string             `json:"run_id,omitempty"`
	PRID               string             `json:"pr_id,omitempty"`
	PRURL              string             `json:"pr_url,omitempty"`
	PRNumber           int                `json:"pr_number,omitempty"`
	PRRepo             string             `json:"pr_repo,omitempty"`
	PRBranch           string             `json:"pr_branch,omitempty"`
	ApprovalID         string             `json:"approval_id,omitempty"`
	ReviewerType       string             `json:"reviewer_type,omitempty"`
	Reviewer           string             `json:"reviewer,omitempty"`
	DecidedBy          string             `json:"decided_by,omitempty"`
	DecidedAt          *time.Time         `json:"decided_at,omitempty"`
	DecisionReason     string             `json:"decision_reason,omitempty"`
	DecisionEvidenceID string             `json:"decision_evidence_id,omitempty"`
	DecisionEvidence   map[string]any     `json:"decision_evidence,omitempty"`
	FailureReason      string             `json:"failure_reason,omitempty"`
	BaseSHA            string             `json:"base_sha,omitempty"`
	CreatedBy          string             `json:"created_by"`
	CreatedAt          time.Time          `json:"created_at"`
	StartedAt          *time.Time         `json:"started_at"`
	ProposedAt         *time.Time         `json:"proposed_at"`
	PROpenedAt         *time.Time         `json:"pr_opened_at"`
	ClosedAt           *time.Time         `json:"closed_at"`
	UpdatedAt          time.Time          `json:"updated_at"`
}

// Failure is one claimed scorer_results row (with its evidence fields).
type Failure struct {
	ScorerResultID string    `json:"scorer_result_id"`
	WorkItemID     string    `json:"work_item_id,omitempty"`
	RunID          string    `json:"run_id,omitempty"`
	WorkerSlug     string    `json:"worker_slug,omitempty"`
	ScorerSlug     string    `json:"scorer_slug"`
	Classification string    `json:"classification,omitempty"`
	Score          float64   `json:"score"`
	Reasoning      string    `json:"reasoning,omitempty"`
	Passed         bool      `json:"passed"`
	Status         string    `json:"status"`
	IsCurrent      bool      `json:"is_current"`
	CreatedAt      time.Time `json:"created_at"`
	CompletedAt    time.Time `json:"completed_at,omitempty"`
}

// WorkerKey normalizes a NULL worker_slug (task-scope scorer) to "_task".
func WorkerKey(slug string) string {
	if slug == "" {
		return TaskWorkerKey
	}
	return slug
}

// WorkerBucket is the eligibility group for one (factory, worker).
type WorkerBucket struct {
	WorkerSlug string
	Failures   int
	Oldest     time.Time
	Trigger    string
}

// EligibilityQuery defines the tick aggregation contract (§4.2).
type EligibilityQuery struct {
	FactoryID    string
	OptInScorers []string
	Threshold    int
	Age          time.Duration
	Trigger      string // "threshold" | "age" | "manual"
	ClaimLimit   int
	Now          time.Time
	// Cooldown excludes workers whose latest rejected/expired/failed/
	// cancelled proposal closed more recently than this (F20-F4).
	Cooldown time.Duration
}

// EvalSummary is the F20-D9 regression gate result stored on the proposal.
type EvalSummary struct {
	BaselineScore    float64   `json:"baseline_score"`
	CandidateScore   float64   `json:"candidate_score"`
	ScoreDelta       float64   `json:"score_delta"`
	PassRateDelta    float64   `json:"pass_rate_delta"`
	CostDeltaTenths  int64     `json:"cost_delta_tenths"`
	DurationDeltaMS  int64     `json:"duration_delta_ms"`
	Regressions      []string  `json:"regressions"`
	SuiteSlug        string    `json:"suite_slug"`
	BenchmarkRunID   string    `json:"benchmark_run_id,omitempty"`
	TotalTrials      int       `json:"total_trials"`
	SucceededTrials  int       `json:"succeeded_trials"`
	UnknownTrials    int       `json:"unknown_trials"`
	FailedTrials     int       `json:"failed_trials"`
	BlockedTrials    int       `json:"blocked_trials"`
	CancelledTrials  int       `json:"cancelled_trials"`
	TimeoutTrials    int       `json:"timeout_trials"`
	Coverage         float64   `json:"coverage"`
	CoverageComplete bool      `json:"coverage_complete"`
	FailReason       string    `json:"fail_reason,omitempty"`
	EvaluatedAt      time.Time `json:"evaluated_at"`
}

// Store persists proposals and their claimed failures.
type Store interface {
	// RecordFailure ingests a current, succeeded, failed scorer result so the
	// eligibility query can aggregate it (used by in-memory/dev backends).
	RecordFailure(ctx context.Context, f Failure) error
	CreateProposal(ctx context.Context, p Proposal, claim []Failure) error
	GetProposal(ctx context.Context, id string) (Proposal, error)
	ListProposals(ctx context.Context, factoryID, status, worker, cursor string, limit int) ([]Proposal, string, error)
	UpdateProposal(ctx context.Context, p Proposal) error
	// ListUnfinished returns queued and running proposals last updated before
	// the given time, across factories.
	ListUnfinished(ctx context.Context, before time.Time) ([]Proposal, error)
	ActiveProposal(ctx context.Context, factoryID, worker string) (Proposal, error)
	ListFailures(ctx context.Context, proposalID string) ([]Failure, error)
	ReleaseFailures(ctx context.Context, proposalID string) error
	EligibleWorkers(ctx context.Context, q EligibilityQuery) ([]WorkerBucket, error)
	ClaimFailures(ctx context.Context, factoryID, worker string, optInScorers []string, limit int) ([]Failure, error)
}

// BudgetSetter is satisfied by budget.TaskBudget.
type BudgetSetter interface {
	SetLimit(taskID string, limit int)
	Limit(taskID string) int
}

// PRRequest / PRResult are the F19 GitHub adapter contract subset used by F20.
// F20 never calls merge.
type PRRequest struct {
	FactoryID string
	Diff      string
	Head      string
	Title     string
	Body      string
}

type PRResult struct {
	ID     string
	Number int
	URL    string
	Repo   string
	Branch string
}

type GitPRAdapter interface {
	CreatePullRequest(ctx context.Context, req PRRequest) (PRResult, error)
	RequestReviewers(ctx context.Context, repo string, number int, logins []string) error
}

// Reviewer is a candidate human reviewer from the workspace member directory.
type Reviewer struct {
	ID          string
	Email       string
	GitHubLogin string
	Role        string // owner | admin | member
	Active      bool
}

type MemberProvider interface {
	ReviewerPool(ctx context.Context, workspaceID, reviewerType string, emails []string) ([]Reviewer, error)
	ResolveGitHubLogin(ctx context.Context, r Reviewer) (string, error)
}

// ApprovalStore is satisfied by router.ApprovalStore (F5 broker).
type ApprovalStore interface {
	Create(ctx context.Context, a capability.Approval) error
	Get(ctx context.Context, id string) (capability.Approval, error)
	Update(ctx context.Context, a capability.Approval) error
}

// EvalRequest / EvalResult are the F18 Candidate Diff Benchmark contract.
type EvalRequest struct {
	FactoryID    string
	SuiteSlug    string
	ProposalID   string
	BaselineSHA  string
	Candidates   []string // diff_patch variants (1..3)
	BudgetTenths int
	// ParentTaskID is the proposal's imp:<id> budget line; BudgetTaskID is
	// the sub-ledger imp:<id>:eval reserved for this regression gate (F20-F2).
	ParentTaskID string
	BudgetTaskID string
}

type EvalResult struct {
	BenchmarkRunID string
	// CandidateDefinitionID is the definition that was measured.
	CandidateDefinitionID string
	BestCandidate         int
	BaselineScore         float64
	CandidateScore        float64
	PassRateDelta         float64
	CostDeltaTenths       int64
	DurationDeltaMS       int64
	Regressions           []string

	// F20-F2 fail-closed coverage accounting. Zero-value is NOT complete:
	// every golden task x repetition x scorer must have succeeded.
	TotalTrials      int
	SucceededTrials  int
	UnknownTrials    int
	FailedTrials     int
	BlockedTrials    int
	CancelledTrials  int
	TimeoutTrials    int
	Coverage         float64
	CoverageComplete bool
	FailReason       string
}

type BenchmarkRunner interface {
	Evaluate(ctx context.Context, req EvalRequest) (EvalResult, error)
}

// ResultInput is the parsed `aegis.improvement_result.v1` report artifact.
type ResultInput struct {
	Target                   string             `json:"target"`
	Repo                     string             `json:"repo"`
	Branch                   string             `json:"branch"`
	HeadSHA                  string             `json:"head_sha"`
	Title                    string             `json:"title"`
	SummaryMD                string             `json:"summary_md"`
	FilesChanged             []string           `json:"files_changed"`
	HarnessComponentsChanged []HarnessComponent `json:"harness_components_changed"`
	DiffPatch                string             `json:"diff_patch"`
	Validation               struct {
		OK     bool     `json:"ok"`
		Errors []string `json:"errors"`
	} `json:"validation"`
}

// Enqueuer is the single dispatch path (queue.Enqueue, invariant §3.10.1).
type Enqueuer interface {
	Enqueue(ctx context.Context, t queue.DispatchTask) (string, error)
}

// PrepareInput is the security-floor resolution request for one improvement
// run (F20-F1). Production wiring implements ImprovementPreparer with
// *worker.Service so improvement runs pass through the same F17
// LoadConfigLayers / isolation / egressBroker / sovereign / readonly floor as
// ordinary worker invocations.
type PrepareInput struct {
	RunID           string
	TaskID          string
	WorkspaceID     string
	PrincipalID     string
	FactoryID       string
	WorkerName      string
	Snapshot        definition.Snapshot
	Engine          string
	Model           string
	ReasoningLevel  string
	Profile         string
	RunnerLabels    []string
	BudgetCapTenths int64
}

// PrepareOutput is the resolved, floor-enforced execution envelope.
type PrepareOutput struct {
	Engine             string
	Model              string
	ReasoningLevel     string
	Profile            string
	Isolation          string
	EgressBroker       bool
	WorkloadToken      string
	WorkerInvocationID string
	RunnerLabels       []string
}

// ImprovementPreparer resolves one improvement run through the F17 worker
// security floor. It must fail closed on any violation.
type ImprovementPreparer interface {
	PrepareImprovement(ctx context.Context, in PrepareInput) (PrepareOutput, error)
}
