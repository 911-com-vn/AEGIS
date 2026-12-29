package eval

import (
	"errors"
	"math"
	"sort"
)

const MaxPrivateRaceJobs = 10

var (
	ErrRaceTooManyJobs    = errors.New("model_race.max_10_jobs")
	ErrRaceNeedJobs       = errors.New("model_race.at_least_1_job_required")
	ErrRaceNeedCandidates = errors.New("model_race.at_least_2_candidates_required")
)

// RaceCandidate describes one engine/model configuration entered into a Monthly 10-Job Private Race.
type RaceCandidate struct {
	Label  string `json:"label"`
	Engine string `json:"engine"`
	Model  string `json:"model"`
}

// RaceJobOutcome is one candidate's result on one private historical job replayed against prove.sh.
type RaceJobOutcome struct {
	JobID              string  `json:"job_id"`
	RedBeforeOK        bool    `json:"red_before_ok"`
	GreenAfterOK       bool    `json:"green_after_ok"`
	SuiteOK            bool    `json:"suite_ok"`
	AISpendUSD         float64 `json:"ai_spend_usd"`
	HumanReviewMinutes float64 `json:"human_review_minutes"`
	DurationMS         int64   `json:"duration_ms"`
}

// Passed reports whether the candidate genuinely proved the job (Red-Before + Green-After + Suite).
func (o RaceJobOutcome) Passed() bool {
	return o.RedBeforeOK && o.GreenAfterOK && o.SuiteOK
}

// RaceCandidateSummary ranks one candidate across the 10-job private race.
type RaceCandidateSummary struct {
	CandidateLabel string           `json:"candidate_label"`
	Engine         string           `json:"engine"`
	Model          string           `json:"model"`
	JobsTotal      int              `json:"jobs_total"`
	JobsPassed     int              `json:"jobs_passed"`
	PassRatePct    float64          `json:"pass_rate_pct"`
	TotalAIUSD     float64          `json:"total_ai_usd"`
	HumanReviewUSD float64          `json:"human_review_usd"`
	CostPerPassUSD float64          `json:"cost_per_pass_usd"`
	AvgDurationMS  int64            `json:"avg_duration_ms"`
	Details        []RaceJobOutcome `json:"details"`
}

// ValidatePrivateRaceSpec enforces the 1..10 job cap and >=2 candidate rule.
func ValidatePrivateRaceSpec(jobIDs []string, candidates []RaceCandidate) error {
	if len(jobIDs) == 0 {
		return ErrRaceNeedJobs
	}
	if len(jobIDs) > MaxPrivateRaceJobs {
		return ErrRaceTooManyJobs
	}
	if len(candidates) < 2 {
		return ErrRaceNeedCandidates
	}
	return nil
}

// RankPrivateRace scores all candidates by true Cost-Per-Pass (AI + human review
// time across ALL jobs including failed ones) and returns the ranked standings
// plus the winning candidate label.
func RankPrivateRace(candidates []RaceCandidate, outcomesByLabel map[string][]RaceJobOutcome, humanHourlyUSD float64) ([]RaceCandidateSummary, string) {
	if humanHourlyUSD <= 0 {
		humanHourlyUSD = 120.0
	}
	rows := make([]RaceCandidateSummary, 0, len(candidates))
	for _, c := range candidates {
		outcomes := outcomesByLabel[c.Label]
		var passed int
		var aiUSD, humanMin float64
		var durSum int64
		for _, o := range outcomes {
			if o.Passed() {
				passed++
			}
			aiUSD += o.AISpendUSD
			humanMin += o.HumanReviewMinutes
			durSum += o.DurationMS
		}
		humanUSD := (humanMin / 60.0) * humanHourlyUSD
		total := len(outcomes)
		passRate := 0.0
		avgDur := int64(0)
		if total > 0 {
			passRate = math.Round((float64(passed)/float64(total))*10000) / 100
			avgDur = durSum / int64(total)
		}
		costPerPass := 0.0
		if passed > 0 {
			costPerPass = math.Round(((aiUSD+humanUSD)/float64(passed))*100) / 100
		}
		rows = append(rows, RaceCandidateSummary{
			CandidateLabel: c.Label,
			Engine:         c.Engine,
			Model:          c.Model,
			JobsTotal:      total,
			JobsPassed:     passed,
			PassRatePct:    passRate,
			TotalAIUSD:     math.Round(aiUSD*100) / 100,
			HumanReviewUSD: math.Round(humanUSD*100) / 100,
			CostPerPassUSD: costPerPass,
			AvgDurationMS:  avgDur,
			Details:        outcomes,
		})
	}
	sort.Slice(rows, func(i, j int) bool {
		// Candidates with >=1 pass always beat 0-pass candidates.
		if (rows[i].JobsPassed > 0) != (rows[j].JobsPassed > 0) {
			return rows[i].JobsPassed > 0
		}
		// Lower true cost-per-pass wins; tie-break by higher pass rate.
		if rows[i].CostPerPassUSD != rows[j].CostPerPassUSD {
			return rows[i].CostPerPassUSD < rows[j].CostPerPassUSD
		}
		return rows[i].PassRatePct > rows[j].PassRatePct
	})
	winner := ""
	if len(rows) > 0 && rows[0].JobsPassed > 0 {
		winner = rows[0].CandidateLabel
	}
	return rows, winner
}
