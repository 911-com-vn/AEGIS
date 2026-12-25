// Package eval implements F18: Scorers + Benchmarks (LLM-as-a-judge and
// benchmark measurement on pinned factory definition snapshots).
package eval

import (
	"context"
	"errors"
	"time"

	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/factory/definition"
)

// Canonical status values (0019_scorers_benchmarks.sql).
const (
	ScorerQueued    = "queued"
	ScorerRunning   = "running"
	ScorerSucceeded = "succeeded"
	ScorerUnknown   = "unknown"

	TriggerAuto      = "auto"
	TriggerManual    = "manual"
	TriggerBenchmark = "benchmark"

	TargetWorker = "worker"
	TargetStage  = "stage"
	TargetTask   = "task"

	SubjectRun      = "run"
	SubjectWorkItem = "work_item"
	SubjectTrial    = "trial"

	RunQueued    = "queued"
	RunRunning   = "running"
	RunScoring   = "scoring"
	RunCompleted = "completed"
	RunFailed    = "failed"
	RunCancelled = "cancelled"

	TrialQueued      = "queued"
	TrialDispatching = "dispatching"
	TrialRunning     = "running"
	TrialBlocked     = "blocked"
	TrialCompleted   = "completed"
	TrialFailed      = "failed"
	TrialCancelled   = "cancelled"

	// Built-in correctness scorer (B2).
	CorrectnessScorer = "__correctness__"

	// Default judge budget when no definition/env override is present (D4, L13).
	DefaultScorerBudgetUSD = 0.50
	DefaultBenchmarkBudgetUSD = 10.0
	DefaultMaxParallel = 4
	MaxAttempts = 3
	BudgetSafetyTenths = 10
	MaxTranscriptBytes = 64 << 10
	MaxInputTokens = 60000
)

// Runtime error codes (lowercase, API surface — distinct from E05xx validator codes).
const (
	ErrCodeJudgeUnresolved         = "judge_unresolved"
	ErrCodeJudgeRouteUnavailable   = "judge_route_unavailable"
	ErrCodeJudgeProviderMismatch   = "judge_provider_route_mismatch"
	ErrCodeJudgeTimeout            = "judge_timeout"
	ErrCodeJudgeProviderError      = "judge_provider_error"
	ErrCodeJudgeAuth               = "judge_auth"
	ErrCodeJudgeInvalidOutput      = "judge_invalid_output"
	ErrCodeBudgetExceeded          = "budget_exhausted"
	ErrCodeBenchmarkNotCancellable = "benchmark_not_cancellable"
	ErrCodeRunNotTerminal          = "run_not_terminal"
	ErrCodeUnknownConfiguration    = "unknown_configuration"
	ErrCodeScorerInapplicable      = "scorer_inapplicable"
	ErrCodeBudgetRequired          = "budget_required"
)

// Sentinel errors used by the service layer and mapped to HTTP codes by routes.
var (
	ErrNotFound             = errors.New("not_found")
	ErrConflict             = errors.New("conflict")
	ErrRunNotTerminal       = errors.New("run_not_terminal")
	ErrJudgeUnresolved      = errors.New("judge_unresolved")
	ErrBudgetRequired       = errors.New("budget_required")
	ErrInvalidRequest       = errors.New("invalid_request")
	ErrBenchmarkNotCancellable = errors.New("benchmark_not_cancellable")
	ErrEvalUnavailable      = errors.New("eval_unavailable")
)

// ScorerResult is one row of scorer_results.
type ScorerResult struct {
	ID                   string    `json:"id"`
	WorkspaceID          string    `json:"workspace_id"`
	FactoryID            string    `json:"factory_id"`
	DefinitionSnapshotID string    `json:"definition_snapshot_id"`
	ScorerSlug           string    `json:"scorer_slug"`
	ScorerName           string    `json:"scorer_name,omitempty"`
	ScorerSHA256         string    `json:"scorer_sha256,omitempty"`
	TargetKind           string    `json:"target_kind"`
	WorkerSlug           string    `json:"worker_slug,omitempty"`
	Stage                string    `json:"stage,omitempty"`
	StageRunID           string    `json:"stage_run_id,omitempty"`
	WorkItemID           string    `json:"work_item_id,omitempty"`
	RunID                string    `json:"run_id,omitempty"`
	TrialID              string    `json:"trial_id,omitempty"`
	SubjectKind          string    `json:"subject_kind"`
	SubjectID            string    `json:"subject_id"`
	Status               string    `json:"status"`
	Classification       string    `json:"classification,omitempty"`
	Score                *float64  `json:"score"`
	Passed               *bool     `json:"passed"`
	Reasoning            string    `json:"reasoning,omitempty"`
	JudgeProvider        string    `json:"judge_provider,omitempty"`
	JudgeModel           string    `json:"judge_model,omitempty"`
	JudgeRoute           string    `json:"judge_route,omitempty"`
	InputTokens          int       `json:"input_tokens,omitempty"`
	OutputTokens         int       `json:"output_tokens,omitempty"`
	CostTenths           int64     `json:"cost_tenths"`
	BudgetTaskID         string    `json:"-"` // 'scor:...' internal accounting key
	BudgetError          string    `json:"budget_error,omitempty"`
	Sampled              bool      `json:"sampled"`
	Trigger              string    `json:"trigger"`
	Attempt              int       `json:"attempt"`
	ErrorCode            string    `json:"error_code,omitempty"`
	ErrorMessage         string    `json:"error_message,omitempty"`
	DedupeKey            string    `json:"-"`
	IsCurrent            bool      `json:"is_current"`
	SupersedesID         string    `json:"-"`
	LeaseExpiresAt       *time.Time `json:"-"`
	CreatedAt            time.Time `json:"created_at"`
	CompletedAt          *time.Time `json:"completed_at,omitempty"`
}

// ScorerResultFilter narrows ListScorerResults.
type ScorerResultFilter struct {
	FactoryID   string
	RunID       string
	WorkItemID  string
	WorkerSlug  string
	Stage       string
	TrialID     string
	Status      string
	Passed      *bool
	Trigger     string
	Current     *bool // default true
	Since       *time.Time
	Until       *time.Time
	Limit       int
	Cursor      string
}

// ScorerStats is the 24h summary embedded in GET /factories/{id}/scorers.
type ScorerStats struct {
	Scored   int     `json:"scored"`
	Succeeded int    `json:"succeeded"`
	Unknown  int     `json:"unknown"`
	Passed   int     `json:"passed"`
	PassRate float64 `json:"pass_rate"`
}

// BenchmarkSuiteRecord is one row of benchmark_suites.
type BenchmarkSuiteRecord struct {
	ID                   string          `json:"id"`
	WorkspaceID          string          `json:"workspace_id"`
	FactoryID            string          `json:"factory_id"`
	DefinitionSnapshotID string          `json:"definition_snapshot_id"`
	SuiteSlug            string          `json:"suite_slug"`
	Name                 string          `json:"name"`
	Description          string          `json:"description,omitempty"`
	TargetKind           string          `json:"target_kind"`
	TargetRef            string          `json:"target_ref,omitempty"`
	SuiteSHA256          string          `json:"suite_sha256"`
	Manifest             map[string]any  `json:"manifest"`
	CreatedAt            time.Time       `json:"created_at"`
}

// BenchmarkTaskRecord is one row of benchmark_tasks.
type BenchmarkTaskRecord struct {
	ID               string    `json:"id"`
	SuiteID          string    `json:"suite_id"`
	TaskSlug         string    `json:"task_slug"`
	Position         int       `json:"position"`
	Title            string    `json:"title"`
	Prompt           string    `json:"prompt"`
	SuccessCriteria  string    `json:"success_criteria"`
	Tags             []string  `json:"tags"`
	StartingRepoRefs []any     `json:"starting_repo_refs"`
	TaskSHA256       string    `json:"task_sha256"`
	CreatedAt        time.Time `json:"created_at"`
}

// BenchmarkRun is one row of benchmark_runs (B1).
type BenchmarkRun struct {
	ID                   string         `json:"id"`
	WorkspaceID          string         `json:"workspace_id"`
	FactoryID            string         `json:"factory_id"`
	DefinitionSnapshotID string         `json:"definition_snapshot_id"`
	SuiteID              string         `json:"suite_id"`
	SuiteSlug            string         `json:"suite_slug"`
	Status               string         `json:"status"`
	Params               map[string]any `json:"params"`
	TrialsTotal          int            `json:"trials_total"`
	BudgetUSD            float64        `json:"budget_usd"`
	JudgeBudgetUSD       float64        `json:"judge_budget_usd"`
	RunCostTenths        int64          `json:"run_cost_tenths"`
	JudgeCostTenths      int64          `json:"judge_cost_tenths"`
	IdempotencyKey       string         `json:"-"`
	CreatedBy            string         `json:"created_by"`
	CreatedAt            time.Time      `json:"created_at"`
	StartedAt            *time.Time     `json:"started_at,omitempty"`
	CompletedAt          *time.Time     `json:"completed_at,omitempty"`
	ErrorCode            string         `json:"error_code,omitempty"`
	ErrorMessage         string         `json:"error_message,omitempty"`
}

// BenchmarkTrial is one row of benchmark_trials.
type BenchmarkTrial struct {
	ID                     string     `json:"id"`
	BenchmarkRunID         string     `json:"benchmark_run_id"`
	SuiteID                string     `json:"suite_id"`
	TaskID                 string     `json:"task_id"`
	TaskSlug               string     `json:"task_slug,omitempty"`
	ConfigurationName      string     `json:"configuration_name"`
	Repetition             int        `json:"repetition"`
	Status                 string     `json:"status"`
	RunID                  string     `json:"run_id,omitempty"`
	WorkItemID             string     `json:"work_item_id,omitempty"`
	TaskBudgetTaskID       string     `json:"task_budget_task_id,omitempty"`
	CostTenths             int64      `json:"cost_tenths"`
	JudgeCostTenths        int64      `json:"judge_cost_tenths"`
	DurationMs             *int64     `json:"duration_ms,omitempty"`
	CorrectnessClass       string     `json:"correctness_classification,omitempty"`
	CorrectnessPassed      *bool      `json:"correctness_passed,omitempty"`
	CorrectnessScore       *float64   `json:"correctness_score,omitempty"`
	ErrorCode              string     `json:"error_code,omitempty"`
	StartedAt              *time.Time `json:"started_at,omitempty"`
	CompletedAt            *time.Time `json:"completed_at,omitempty"`
	CreatedAt              time.Time  `json:"created_at"`
}

// Store is the persistence surface implemented by MemoryStore and PostgresStore.
type Store interface {
	InsertScorerResult(ctx context.Context, r ScorerResult) (ScorerResult, bool, error)
	GetScorerResult(ctx context.Context, id string) (ScorerResult, error)
	ListScorerResults(ctx context.Context, filter ScorerResultFilter) ([]ScorerResult, error)
	ClaimScorerResult(ctx context.Context, id string, maxAttempt int, lease time.Duration, now time.Time) (*ScorerResult, error)
	SaveScorerResult(ctx context.Context, r ScorerResult) error
	SupersedeCurrent(ctx context.Context, r ScorerResult) error
	StaleScorerResults(ctx context.Context, before time.Time, limit int) ([]ScorerResult, error)
	Stats24h(ctx context.Context, factoryID, scorerSlug string, now time.Time) (ScorerStats, error)

	UpsertBenchmarkSuite(ctx context.Context, suite BenchmarkSuiteRecord, tasks []BenchmarkTaskRecord) error
	GetBenchmarkSuite(ctx context.Context, definitionSnapshotID, suiteSlug string) (BenchmarkSuiteRecord, []BenchmarkTaskRecord, error)
	ListBenchmarkSuites(ctx context.Context, definitionSnapshotID string) ([]BenchmarkSuiteRecord, error)
	CreateBenchmarkRun(ctx context.Context, run BenchmarkRun, trials []BenchmarkTrial) (BenchmarkRun, []BenchmarkTrial, bool, error)
	GetBenchmarkRun(ctx context.Context, id string) (BenchmarkRun, error)
	ListBenchmarkRuns(ctx context.Context, factoryID string, limit int) ([]BenchmarkRun, error)
	// ListActiveBenchmarkRuns returns queued and running runs, oldest first.
	ListActiveBenchmarkRuns(ctx context.Context, limit int) ([]BenchmarkRun, error)
	ListTrials(ctx context.Context, runID, cursor string, limit int) ([]BenchmarkTrial, string, error)
	ClaimTrials(ctx context.Context, runID string, maxParallel int, now time.Time, limit int) ([]BenchmarkTrial, error)
	SaveTrial(ctx context.Context, t BenchmarkTrial) error
	CancelRun(ctx context.Context, runID string, now time.Time) (bool, error)
	UpdateRunCosts(ctx context.Context, runID string, runCost, judgeCost int64) error
	SetRunStatus(ctx context.Context, runID, status string, completed bool, now time.Time) error
}

// DefinitionSource reads immutable F15 snapshots (definition.Store compatible).
type DefinitionSource interface {
	Snapshot(ctx context.Context, fdefID string) (definition.Snapshot, error)
}

// TaskBudget is the subset of internal/budget.TaskBudget used by F18 (R24).
// All scorer/judge spend MUST use a "scor:" task budget, never a "tsk_" one.
type TaskBudget interface {
	SetLimit(taskID string, limit int)
	TryCharge(ctx context.Context, taskID string, amount int) error
	Spent(taskID string) int
	Limit(taskID string) int
}

// AuditAppender is the subset of audit.Ledger used by F18.
type AuditAppender interface {
	Append(ctx context.Context, ev audit.Event) (int64, error)
}

// EnqueueJob describes an Asynq job handed to the caller's enqueuer.
type EnqueueJob struct {
	Type    string // "scorer:judge", "benchmark:launch", "eval:tick"
	Queue   string // "eval"
	TaskID  string // idempotent Asynq TaskID
	Payload []byte
	MaxRetry int
}

// JobEnqueuer is wired to the gateway's Asynq client in cmd/gatewayd.
type JobEnqueuer interface {
	EnqueueEval(ctx context.Context, job EnqueueJob) error
}
