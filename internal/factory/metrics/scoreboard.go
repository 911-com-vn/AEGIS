package metrics

import (
	"math"
	"sort"
	"strings"
)

// ScoreboardConfig tunes the 5-Metric Software Factory Scoreboard (Section 08).
type ScoreboardConfig struct {
	HumanReviewHourlyUSD float64 // default $120/hr
	TargetMergedRatePct  float64 // default 50%
	MaxTouchesThreshold  float64 // default 2.0
}

// ModelScoreRow breaks down true cost-per-merged-change per model/engine to
// expose the "Cheap Model Trap" (cheap AI tokens that burn human review time).
type ModelScoreRow struct {
	Engine            string  `json:"engine"`
	Model             string  `json:"model"`
	StartedCount      int     `json:"started_count"`
	MergedCount       int     `json:"merged_count"`
	MergedRatePct     float64 `json:"merged_rate_pct"`
	TotalAIUSD        float64 `json:"total_ai_usd"`
	TotalHumanUSD     float64 `json:"total_human_usd"`
	CostPerMergedUSD  float64 `json:"cost_per_merged_usd"`
	CheapModelWarning bool    `json:"cheap_model_warning"`
}

// ScoreboardInput aggregates persisted factory runs, PRs, and spend rows.
type ScoreboardInput struct {
	TotalStarted        int
	TotalAISpendTenths  int64 // authoritative task_budget sum (ALL tries, including discarded!)
	HumanReviewMinutes  float64
	PRs                 []PullRequest
	CriticalRevertPaths []string // e.g. auth, pay, billing, migrations
	ModelSamples        []ModelAttemptSample
	Config              ScoreboardConfig
}

// ModelAttemptSample is one started attempt attributed to an engine/model.
type ModelAttemptSample struct {
	Engine             string
	Model              string
	Merged             bool
	AISpendTenths      int64
	HumanReviewMinutes float64
}

// ScoreboardResult is the 5-Metric Software Factory Scoreboard.
type ScoreboardResult struct {
	CostPerMergedUSD      float64         `json:"cost_per_merged_usd"`
	TotalAIUSD            float64         `json:"total_ai_usd"`
	TotalHumanReviewUSD   float64         `json:"total_human_review_usd"`
	TouchesPerChange      float64         `json:"touches_per_change"`
	MergedOutOfStartedPct float64         `json:"merged_out_of_started_pct"`
	MergedCount           int             `json:"merged_count"`
	StartedCount          int             `json:"started_count"`
	UndoneLaterCount      int             `json:"undone_later_count"`
	UndoneCriticalCount   int             `json:"undone_critical_count"`
	DaysOrderToLiveP50    float64         `json:"days_order_to_live_p50"`
	DaysOrderToLiveP90    float64         `json:"days_order_to_live_p90"`
	Alerts                []string        `json:"alerts"`
	ByModel               []ModelScoreRow `json:"by_model"`
}

// ComputeScoreboard calculates the 5 plain metrics from authoritative spend + PRs:
//  1. Cost of each merged change (AI + human time, INCLUDING thrown-away tries)
//  2. Touches for each change (alert if > 2)
//  3. Merged out of started (alert if < 50%)
//  4. Undone later (alert if any on critical/money/auth paths)
//  5. Days from order to live (p50 & p90)
func ComputeScoreboard(in ScoreboardInput) ScoreboardResult {
	cfg := in.Config
	if cfg.HumanReviewHourlyUSD <= 0 {
		cfg.HumanReviewHourlyUSD = 120.0
	}
	if cfg.TargetMergedRatePct <= 0 {
		cfg.TargetMergedRatePct = 50.0
	}
	if cfg.MaxTouchesThreshold <= 0 {
		cfg.MaxTouchesThreshold = 2.0
	}

	out := ScoreboardResult{
		StartedCount: in.TotalStarted,
		Alerts:       []string{},
		ByModel:      []ModelScoreRow{},
	}

	out.TotalAIUSD = round2(float64(in.TotalAISpendTenths) / TenthsPerUSD)
	out.TotalHumanReviewUSD = round2((in.HumanReviewMinutes / 60.0) * cfg.HumanReviewHourlyUSD)

	var touchesSum int
	var leadDays []float64
	for _, pr := range in.PRs {
		if pr.MergedAt != nil {
			out.MergedCount++
			touchesSum += pr.HumanTouchpoints
			if pr.KickoffAt != nil && !pr.MergedAt.Before(*pr.KickoffAt) {
				days := pr.MergedAt.Sub(*pr.KickoffAt).Hours() / 24.0
				leadDays = append(leadDays, days)
			}
			if pr.RevertedByPR != "" || pr.RevertDetectedAt != nil {
				out.UndoneLaterCount++
				if isCriticalPR(pr, in.CriticalRevertPaths) {
					out.UndoneCriticalCount++
				}
			}
		}
	}

	if out.StartedCount < out.MergedCount {
		out.StartedCount = out.MergedCount
	}
	if out.MergedCount > 0 {
		out.CostPerMergedUSD = round2((out.TotalAIUSD + out.TotalHumanReviewUSD) / float64(out.MergedCount))
		out.TouchesPerChange = round2(float64(touchesSum) / float64(out.MergedCount))
	}
	if out.StartedCount > 0 {
		out.MergedOutOfStartedPct = round2((float64(out.MergedCount) / float64(out.StartedCount)) * 100.0)
	}
	if len(leadDays) > 0 {
		sort.Float64s(leadDays)
		out.DaysOrderToLiveP50 = round2(percentileFloat(leadDays, 0.50))
		out.DaysOrderToLiveP90 = round2(percentileFloat(leadDays, 0.90))
	}

	if out.TouchesPerChange > cfg.MaxTouchesThreshold {
		out.Alerts = append(out.Alerts, "high_human_touches")
	}
	if out.StartedCount > 0 && out.MergedOutOfStartedPct < cfg.TargetMergedRatePct {
		out.Alerts = append(out.Alerts, "low_merge_rate")
	}
	if out.UndoneCriticalCount > 0 {
		out.Alerts = append(out.Alerts, "critical_revert_detected")
	}

	// Per-model breakdown (detects the Cheap Model Trap)
	type agg struct {
		engine  string
		model   string
		started int
		merged  int
		aiT     int64
		hMin    float64
	}
	byKey := map[string]*agg{}
	for _, s := range in.ModelSamples {
		key := s.Engine + "::" + s.Model
		a, ok := byKey[key]
		if !ok {
			a = &agg{engine: s.Engine, model: s.Model}
			byKey[key] = a
		}
		a.started++
		if s.Merged {
			a.merged++
		}
		a.aiT += s.AISpendTenths
		a.hMin += s.HumanReviewMinutes
	}
	for _, a := range byKey {
		aiUSD := round2(float64(a.aiT) / TenthsPerUSD)
		hUSD := round2((a.hMin / 60.0) * cfg.HumanReviewHourlyUSD)
		rate := 0.0
		if a.started > 0 {
			rate = round2((float64(a.merged) / float64(a.started)) * 100.0)
		}
		cpm := 0.0
		if a.merged > 0 {
			cpm = round2((aiUSD + hUSD) / float64(a.merged))
		}
		row := ModelScoreRow{
			Engine:            a.engine,
			Model:             a.model,
			StartedCount:      a.started,
			MergedCount:       a.merged,
			MergedRatePct:     rate,
			TotalAIUSD:        aiUSD,
			TotalHumanUSD:     hUSD,
			CostPerMergedUSD:  cpm,
			CheapModelWarning: a.started >= 5 && rate < cfg.TargetMergedRatePct && hUSD > aiUSD,
		}
		out.ByModel = append(out.ByModel, row)
	}
	sort.Slice(out.ByModel, func(i, j int) bool {
		if out.ByModel[i].CostPerMergedUSD == 0 {
			return false
		}
		if out.ByModel[j].CostPerMergedUSD == 0 {
			return true
		}
		return out.ByModel[i].CostPerMergedUSD < out.ByModel[j].CostPerMergedUSD
	})
	return out
}

func isCriticalPR(pr PullRequest, keywords []string) bool {
	if len(keywords) == 0 {
		keywords = []string{"auth", "pay", "billing", "login", "migration", "secret"}
	}
	haystack := strings.ToLower(pr.Title + " " + pr.HeadBranch)
	for _, kw := range keywords {
		if kw != "" && strings.Contains(haystack, strings.ToLower(kw)) {
			return true
		}
	}
	return false
}

func percentileFloat(sorted []float64, p float64) float64 {
	if len(sorted) == 0 {
		return 0
	}
	if len(sorted) == 1 {
		return sorted[0]
	}
	idx := p * float64(len(sorted)-1)
	lo := int(math.Floor(idx))
	hi := int(math.Ceil(idx))
	if lo == hi {
		return sorted[lo]
	}
	frac := idx - float64(lo)
	return sorted[lo]*(1-frac) + sorted[hi]*frac
}
