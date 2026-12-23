// Package metrics computes F20 factory metrics strictly from the single
// authoritative money source `task_budget` (R17 / F20-D6). scorer_results and
// benchmark_runs cost fields are loaded for evidence only and are NEVER summed
// into any USD figure.
package metrics

import (
	"errors"
	"time"
)

const (
	MaxWindowDays    = 366
	SnapshotTTL      = 15 * time.Minute
	RefreshThrottle  = 60 * time.Second
	SchemaVersion    = 1
	TenthsPerUSD     = 1000.0
	MSPerHour        = 3_600_000.0
)

var (
	ErrBadRange        = errors.New("metrics.bad_range")
	ErrRangeTooLarge   = errors.New("metrics.range_too_large")
	ErrBadGranularity  = errors.New("metrics.bad_granularity")
	ErrFactoryNotFound = errors.New("factory.not_found")
	ErrRefreshThrottled = errors.New("metrics.refresh_throttled")
)

// Config carries x-aegis.metrics plus the factory's declared repositories.
type Config struct {
	PlatformHourlyRateUSD float64
	AgentLogins           []string
	Repos                 []string // "owner/name" from active definition
	ReposWithWebhook      []string // repos with F19 webhook coverage for Adoption
}

// TaskSpend is one row of task_budget (view v_factory_task_spend).
type TaskSpend struct {
	TaskID             string
	SpentTenths        int64
	RuntimeChargeTenths int64
	RuntimeMS          int64
	UpdatedAt          time.Time
}

// ScorerResult is one current, succeeded scorer_results row. CostTenths is
// deliberately included so golden tests can prove it is ignored (R17).
type ScorerResult struct {
	ID          string
	ScorerSlug  string
	RunID       string
	Passed      bool
	Status      string
	IsCurrent   bool
	CompletedAt time.Time
	CostTenths  int64
}

// WorkItem links a budget task to PR attribution and kickoff time.
type WorkItem struct {
	ID           string
	BudgetTaskID string
	CreatedAt    time.Time
}

// PullRequest is one row of factory_pull_requests plus its events.
type PullRequest struct {
	ID                   string
	Repo                 string
	Number               int
	URL                  string
	Title                string
	Author               string
	AuthorType           string
	State                string
	WorkItemID           string
	ImprovementID        string
	HeadBranch           string
	HeadSHA              string
	MergeCommitSHA       string
	KickoffAt            *time.Time
	OpenedAt             *time.Time
	FirstReviewAt        *time.Time
	FirstHumanReviewAt   *time.Time
	MergedAt             *time.Time
	ClosedAt             *time.Time
	LastActivityAt       *time.Time
	HumanTouchpoints     int
	RevertedByPR         string
	RevertDetectedAt     *time.Time
	Events               []PREvent
}

// PREvent is one row of factory_pr_events (dedupe_key enforces idempotency).
type PREvent struct {
	DedupeKey  string
	Kind       string
	Actor      string
	ActorType  string
	OccurredAt time.Time
	Payload    map[string]any
}

// WorkItemEvent is one row of work_item_events (F16 human touchpoints).
type WorkItemEvent struct {
	WorkItemID string
	OccurredAt time.Time
	Type       string
	ActorType  string
	ActorID    string
}

// ImprovementEval is the eval_summary of an F20 improvement proposal.
type ImprovementEval struct {
	ScoreDelta   float64
	Evaluated    bool
	Regressions  []string
}

// ImprovementProposal is one row of improvement_proposals needed by the
// self_improvement metric group.
type ImprovementProposal struct {
	ID            string
	Status        string
	Mode          string
	PRURL         string
	CreatedAt     time.Time
	PROpenedAt    *time.Time
	DecidedAt     *time.Time
	EvalSummary   *ImprovementEval
}

// Data is the complete factory-scoped input dataset. Repos lists the active
// definition repositories for Adoption denominators.
type Data struct {
	TaskSpend           []TaskSpend
	BenchmarkTaskIDs    []string
	ScorerResults       []ScorerResult
	WorkItems           []WorkItem
	StageRuns           []StageRunTask
	PullRequests        []PullRequest
	WorkItemEvents      []WorkItemEvent
	ImprovementProposals []ImprovementProposal
}

// StageRunTask links a stage run to its work item and budget task fallback.
type StageRunTask struct {
	WorkItemID string
	TaskID     string
}

// Window is the UTC [from,to) query window.
type Window struct {
	From       time.Time `json:"from"`
	To         time.Time `json:"to"`
	Timezone   string    `json:"timezone"`
	Granularity string   `json:"granularity"`
}

// Envelope is the GET /api/v1/factories/{id}/metrics response (§5.4).
type Envelope struct {
	FactoryID       string          `json:"factory_id"`
	Window          Window          `json:"window"`
	AsOf            time.Time       `json:"as_of"`
	Cached          bool            `json:"cached"`
	Spend           SpendMetrics    `json:"spend"`
	Efficiency      EfficiencyMetrics `json:"efficiency"`
	Productivity    ProductivityMetrics `json:"productivity"`
	Scorers         ScorerMetrics   `json:"scorers"`
	Autonomy        AutonomyMetrics `json:"autonomy"`
	Adoption        AdoptionMetrics `json:"adoption"`
	SelfImprovement SelfImprovementMetrics `json:"self_improvement"`
	Coverage        Coverage        `json:"coverage"`
}

type SpendSeriesPoint struct {
	Bucket      string  `json:"bucket"`
	TotalUSD    float64 `json:"total_usd"`
	InferenceUSD float64 `json:"inference_usd"`
	ComputeUSD  float64 `json:"compute_usd"`
	PlatformUSD float64 `json:"platform_usd"`
}

type SpendMetrics struct {
	TotalUSD            float64           `json:"total_usd"`
	InferenceUSD        float64           `json:"inference_usd"`
	ComputeUSD          float64           `json:"compute_usd"`
	PlatformUSD         float64           `json:"platform_usd"`
	BackgroundUSD       float64           `json:"background_usd"`
	AgentHours          float64           `json:"agent_hours"`
	AgentHoursAvgPerRun *float64          `json:"agent_hours_avg_per_run"`
	Series              []SpendSeriesPoint `json:"series"`
}

type ExpensivePR struct {
	PR     string  `json:"pr"`
	URL    string  `json:"url"`
	CostUSD float64 `json:"cost_usd"`
	Status string  `json:"status"`
}

type EfficiencyMetrics struct {
	CostPerMergedPRUSD    *float64      `json:"cost_per_merged_pr_usd"`
	PRsMergedPerUSD1k     *float64      `json:"prs_merged_per_usd_1k"`
	AgentHoursPerMergedPR *float64      `json:"agent_hours_per_merged_pr"`
	MostExpensivePRs      []ExpensivePR `json:"most_expensive_prs"`
}

type CycleTime struct {
	KickoffToPROpenHours    *float64 `json:"kickoff_to_pr_open_hours"`
	PROpenToFirstReviewHours *float64 `json:"pr_open_to_first_review_hours"`
	FirstReviewToMergeHours *float64 `json:"first_review_to_merge_hours"`
	KickoffToMergeHours     *float64 `json:"kickoff_to_merge_hours"`
}

type ProductivityMetrics struct {
	PRsOpened                  int       `json:"prs_opened"`
	PRsShipped                 int       `json:"prs_shipped"`
	PRsAbandoned               int       `json:"prs_abandoned"`
	MedianFirstReviewWaitHours *float64  `json:"median_first_review_wait_hours"`
	CycleTime                  CycleTime `json:"cycle_time"`
	RevertRate                 *float64  `json:"revert_rate"`
	RevertedPRs                int       `json:"reverted_prs"`
}

type ScorerBySlug struct {
	Slug     string  `json:"slug"`
	PassRate float64 `json:"pass_rate"`
	Results  int     `json:"results"`
}

type LowestScorer struct {
	Slug     string  `json:"slug"`
	PassRate float64 `json:"pass_rate"`
}

type ScorerMetrics struct {
	OverallPassRate  *float64       `json:"overall_pass_rate"`
	ResultsEvaluated int            `json:"results_evaluated"`
	RunsEvaluated    int            `json:"runs_evaluated"`
	LowestScorer     *LowestScorer  `json:"lowest_scorer"`
	ImprovingScorers []string       `json:"improving_scorers"`
	ByScorer         []ScorerBySlug `json:"by_scorer"`
}

type AutonomyMetrics struct {
	HumanTouchpointsPerMergedPR *float64 `json:"human_touchpoints_per_merged_pr"`
	TotalHumanTouchpoints       int      `json:"total_human_touchpoints"`
	MergedPRs                   int      `json:"merged_prs"`
}

type AdoptionByRepo struct {
	Repo          string `json:"repo"`
	FactoryPRs    int    `json:"factory_merged_prs"`
	RepoPRs       int    `json:"repo_merged_prs"`
}

type AdoptionMetrics struct {
	FactoryShareOfMergedPRs *float64         `json:"factory_share_of_merged_prs"`
	FactoryMergedPRs        int              `json:"factory_merged_prs"`
	RepoMergedPRs           int              `json:"repo_merged_prs"`
	ByRepo                  []AdoptionByRepo `json:"by_repo"`
	Complete                bool             `json:"complete"`
}

type SelfImprovementMetrics struct {
	Proposals             int      `json:"proposals"`
	PRsOpened             int      `json:"prs_opened"`
	Accepted              int      `json:"accepted"`
	Merged                int      `json:"merged"`
	MergeRate             *float64 `json:"merge_rate"`
	RegressionGatePassRate *float64 `json:"regression_gate_pass_rate"`
	AvgScoreGain          *float64 `json:"avg_score_gain"`
}

type Coverage struct {
	Notes []string `json:"notes"`
}
