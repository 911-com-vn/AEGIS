package watcher

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/aegis/aegis/internal/decision"
)

const (
	LevelWatch   = "watch"
	LevelExplain = "explain"
	LevelSuggest = "suggest"
	LevelAct     = "act"
)

var (
	ErrAutoActForbidden = errors.New("watcher.auto_act_forbidden")
	ErrKillSwitchActive = errors.New("watcher.kill_switch_active")
)

// MetricSnapshot holds the 3 post-merge graphs monitored every 10 minutes for 24h.
type MetricSnapshot struct {
	ErrorRate    float64 `json:"error_rate"`     // fraction 0..1 (e.g. 0.005 = 0.5%)
	LatencyP95MS float64 `json:"latency_p95_ms"` // milliseconds
	ThroughputRPM float64 `json:"throughput_rpm"` // requests/orders per minute
}

// Policy defines a factory's position on the 4-Step Autonomy Ladder.
type Policy struct {
	WorkspaceID          string `json:"workspace_id"`
	FactoryID            string `json:"factory_id"`
	AutonomyLevel        string `json:"autonomy_level"` // watch | explain | suggest | act
	WatchWindowHours     int    `json:"watch_window_hours"`
	PollIntervalMinutes  int    `json:"poll_interval_minutes"`
	ConsecutiveCleanRuns int    `json:"consecutive_clean_runs"`
	ExplainAgreements    int    `json:"explain_agreements"`
	ExplainTotal         int    `json:"explain_total"`
	MetricsWebhookURL    string `json:"metrics_webhook_url,omitempty"`
	KillSwitchEnabled    bool   `json:"kill_switch_enabled"`
}

// Watch represents one active 24h post-merge monitoring window.
type Watch struct {
	ID              string         `json:"id"`
	WorkspaceID     string         `json:"workspace_id"`
	FactoryID       string         `json:"factory_id"`
	WorkItemID      string         `json:"work_item_id"`
	Repo            string         `json:"repo"`
	PRNumber        int            `json:"pr_number"`
	MergeCommitSHA  string         `json:"merge_commit_sha"`
	RiskLevel       string         `json:"risk_level"`
	TouchedPaths    []string       `json:"touched_paths"`
	UndoPlan        string         `json:"undo_plan"`
	RolloutStage    string         `json:"rollout_stage"`
	Status          string         `json:"status"`
	BaselineMetrics MetricSnapshot `json:"baseline_metrics"`
	LatestMetrics   MetricSnapshot `json:"latest_metrics"`
	AnomalySummary  string         `json:"anomaly_summary,omitempty"`
	ExplanationText string         `json:"explanation_text,omitempty"`
	HumanAgreed     *bool          `json:"human_agreed,omitempty"`
	StartedAt       time.Time      `json:"started_at"`
	ExpiresAt       time.Time      `json:"expires_at"`
	ClosedAt        *time.Time     `json:"closed_at,omitempty"`
}

// EvaluationResult is the deterministic output of evaluating one metric sample.
type EvaluationResult struct {
	AnomalyDetected bool                         `json:"anomaly_detected"`
	AnomalySummary  string                       `json:"anomaly_summary,omitempty"`
	NextStatus      string                       `json:"next_status"`
	ShouldAutoUndo  bool                         `json:"should_auto_undo"`
	BlockReason     string                       `json:"block_reason,omitempty"`
	Attribution     *decision.AnomalyAttribution `json:"attribution,omitempty"`
}

var neverAutoActPathTokens = []string{
	"auth", "pay", "billing", "migration", "migrations", "secret", "data", "wallet", "ledger",
}

// CanAutoAct enforces the hard safety lock from Section 06:
// Auto-undo ("act") is ONLY allowed when risk_level == "low", kill switch is OFF,
// and ZERO money/auth/data/migration paths were touched.
func CanAutoAct(policy Policy, w Watch) error {
	if policy.KillSwitchEnabled {
		return ErrKillSwitchActive
	}
	if policy.AutonomyLevel != LevelAct {
		return fmt.Errorf("%w: autonomy_level=%s", ErrAutoActForbidden, policy.AutonomyLevel)
	}
	if w.RiskLevel != "low" {
		return fmt.Errorf("%w: risk_level=%s (only low allowed)", ErrAutoActForbidden, w.RiskLevel)
	}
	for _, p := range w.TouchedPaths {
		lower := strings.ToLower(strings.ReplaceAll(p, "\\", "/"))
		for _, tok := range neverAutoActPathTokens {
			if strings.Contains(lower, tok) {
				return fmt.Errorf("%w: sensitive_path=%s", ErrAutoActForbidden, p)
			}
		}
	}
	return nil
}

// DetectAnomaly compares latest 3 graphs against yesterday's baseline:
//   - Error rate > 2x baseline (and >= 1% absolute)
//   - Latency p95 > 1.5x baseline (and >= +50ms)
//   - Throughput drops > 30% below baseline (when baseline >= 10 rpm)
func DetectAnomaly(baseline, latest MetricSnapshot) (bool, string) {
	var reasons []string
	if latest.ErrorRate >= 0.01 && (baseline.ErrorRate <= 0 || latest.ErrorRate > baseline.ErrorRate*2.0) {
		reasons = append(reasons, fmt.Sprintf("error_rate %.2f%% vs baseline %.2f%%", latest.ErrorRate*100, baseline.ErrorRate*100))
	}
	if baseline.LatencyP95MS > 0 && latest.LatencyP95MS > baseline.LatencyP95MS*1.5 && (latest.LatencyP95MS-baseline.LatencyP95MS) >= 50 {
		reasons = append(reasons, fmt.Sprintf("latency_p95 %.0fms vs baseline %.0fms", latest.LatencyP95MS, baseline.LatencyP95MS))
	}
	if baseline.ThroughputRPM >= 10 && latest.ThroughputRPM < baseline.ThroughputRPM*0.70 {
		reasons = append(reasons, fmt.Sprintf("throughput %.1f rpm vs baseline %.1f rpm", latest.ThroughputRPM, baseline.ThroughputRPM))
	}
	if len(reasons) == 0 {
		return false, ""
	}
	return true, strings.Join(reasons, "; ")
}

// EvaluateSample applies the 4-Step Autonomy Ladder deterministically.
func EvaluateSample(policy Policy, w Watch, sample MetricSnapshot) EvaluationResult {
	anom, summary := DetectAnomaly(w.BaselineMetrics, sample)
	if !anom {
		return EvaluationResult{
			AnomalyDetected: false,
			NextStatus:      "watching",
		}
	}
	res := EvaluationResult{
		AnomalyDetected: true,
		AnomalySummary:  summary,
	}
	switch policy.AutonomyLevel {
	case LevelWatch, "":
		res.NextStatus = "alert"
	case LevelExplain:
		res.NextStatus = "explained"
	case LevelSuggest:
		res.NextStatus = "undo_suggested"
	case LevelAct:
		if err := CanAutoAct(policy, w); err != nil {
			// Fail-closed: downgrade to undo_suggested so a human approves.
			res.NextStatus = "undo_suggested"
			res.ShouldAutoUndo = false
			res.BlockReason = err.Error()
		} else {
			res.NextStatus = "undo_executed"
			res.ShouldAutoUndo = true
		}
	default:
		res.NextStatus = "alert"
	}
	return res
}

// EvaluateSampleWithAttribution runs deterministic EvaluateSample (including
// CanAutoAct's hard safety lock) and, when an anomaly is detected and Decision 2
// is enabled, correlates the anomaly against the merged PR diff (~150ms).
// Fail-closed: if LevelAct would auto-undo but attribution shows an unrelated
// external/infra outage (LikelyCausedByPR < 0.70), downgrades to undo_suggested
// so a human confirms instead of reverting an innocent PR.
func EvaluateSampleWithAttribution(ctx context.Context, cli *decision.Client, sovereign bool, policy Policy, w Watch, sample MetricSnapshot, diffSummary string) EvaluationResult {
	res := EvaluateSample(policy, w, sample)
	if !res.AnomalyDetected || cli == nil || !cli.Enabled() || sovereign {
		return res
	}
	attr := cli.AttributePostMergeAnomaly(ctx, sovereign, w.Repo, res.AnomalySummary, w.TouchedPaths, diffSummary)
	if attr.Source == "fallback" {
		return res
	}
	res.Attribution = &attr
	if res.ShouldAutoUndo && attr.LikelyCausedByPR < 0.70 {
		res.ShouldAutoUndo = false
		res.NextStatus = "undo_suggested"
		res.BlockReason = fmt.Sprintf("anomaly_attribution_uncertain: cause=%s prob=%.2f", attr.CauseCategory, attr.LikelyCausedByPR)
	}
	return res
}

// CanPromoteToNextLevel reports whether a factory has earned trust to step up
// on the 4-Step Autonomy Ladder (e.g., 9/10 explain agreement before Suggest/Act).
func CanPromoteToNextLevel(p Policy) (nextLevel string, eligible bool, reason string) {
	switch p.AutonomyLevel {
	case LevelWatch, "":
		if p.ConsecutiveCleanRuns >= 10 {
			return LevelExplain, true, "10+ clean watch windows completed"
		}
		return LevelExplain, false, fmt.Sprintf("need 10 clean watch windows (have %d)", p.ConsecutiveCleanRuns)
	case LevelExplain:
		if p.ExplainTotal >= 10 && float64(p.ExplainAgreements)/float64(p.ExplainTotal) >= 0.90 {
			return LevelSuggest, true, "90%+ human agreement across >=10 explanations"
		}
		return LevelSuggest, false, fmt.Sprintf("need >=9/10 agreement (have %d/%d)", p.ExplainAgreements, p.ExplainTotal)
	case LevelSuggest:
		if p.ExplainTotal >= 10 && float64(p.ExplainAgreements)/float64(p.ExplainTotal) >= 0.90 {
			return LevelAct, true, "ready for low-risk auto-undo"
		}
		return LevelAct, false, "maintain >=90% agreement before enabling low-risk auto-act"
	default:
		return LevelAct, false, "already at highest autonomy level"
	}
}
