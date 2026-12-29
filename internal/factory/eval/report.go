package eval

import (
	"math"
	"sort"
	"strings"
)

// ScoreSummary counts only succeeded scores; unknown is tracked separately and
// is never imputed as pass or fail (F18 §5.3.6, §6.5).
type ScoreSummary struct {
	Passed   int     `json:"passed"`
	Scored   int     `json:"scored"`
	Unknown  int     `json:"unknown"`
	PassRate float64 `json:"pass_rate"`
	AvgScore float64 `json:"avg_score"`
}

func (s *ScoreSummary) addResult(r ScorerResult) {
	switch r.Status {
	case ScorerSucceeded:
		s.Scored++
		if r.Passed != nil && *r.Passed {
			s.Passed++
		}
		if r.Score != nil {
			s.AvgScore += *r.Score
		} else {
			s.AvgScore += 0
		}
	case ScorerUnknown:
		s.Unknown++
	}
}

func (s *ScoreSummary) finish() {
	if s.Scored > 0 {
		s.PassRate = math.Round(float64(s.Passed)/float64(s.Scored)*1000) / 1000
		s.AvgScore = math.Round(s.AvgScore/float64(s.Scored)*1000) / 1000
	}
}

// PerTaskReport is one task's roll-up inside a configuration.
type PerTaskReport struct {
	TaskSlug            string  `json:"task_slug"`
	Trials              int     `json:"trials"`
	CorrectnessPassRate float64 `json:"correctness_pass_rate"`
	AvgCostTenths       int64   `json:"avg_cost_tenths"`
	Flaky               bool    `json:"flaky,omitempty"`
	correctnessScored   int
	correctnessPassed   int
}

// ConfigReport aggregates trials and scorer results by configuration.
type ConfigReport struct {
	Name        string                  `json:"name"`
	Trials      int                     `json:"trials"`
	Correctness ScoreSummary            `json:"correctness"`
	Scorers     map[string]ScoreSummary `json:"scorers"`
	Cost        struct {
		TotalTenths       int64 `json:"total_tenths"`
		AvgTenthsPerTrial int64 `json:"avg_tenths_per_trial"`
	} `json:"cost"`
	Duration struct {
		AvgMs int64 `json:"avg_ms"`
	} `json:"duration"`
	PerTask    []PerTaskReport `json:"per_task"`
	FlakyTasks []string        `json:"flaky_tasks,omitempty"`
}

// TrialReportView is the per-trial view embedded in GET /benchmarks/runs/{id}.
type TrialReportView struct {
	ID                string                    `json:"id"`
	TaskSlug          string                    `json:"task_slug"`
	Configuration     string                    `json:"configuration"`
	Repetition        int                       `json:"repetition"`
	Status            string                    `json:"status"`
	RunID             string                    `json:"run_id"`
	WorkItemID        string                    `json:"work_item_id"`
	CostTenths        int64                     `json:"cost_tenths"`
	JudgeCostTenths   int64                     `json:"judge_cost_tenths"`
	CorrectnessPassed *bool                     `json:"correctness_passed"`
	Scores            map[string]map[string]any `json:"scores"`
}

// CandidateDelta is the B8 candidate diff mode result for F20 regression gates.
type CandidateDelta struct {
	PassRateDelta   float64  `json:"pass_rate_delta"`
	AvgScoreDelta   float64  `json:"avg_score_delta"`
	CostDeltaTenths int64    `json:"cost_delta_tenths"`
	DurationDeltaMS int64    `json:"duration_delta_ms"`
	Regressions     []string `json:"regressions"`
	// F20-F2 fail-closed coverage accounting for the candidate arm.
	CandidateTrials  int     `json:"candidate_trials"`
	CandidateScored  int     `json:"candidate_scored"`
	UnknownTrials    int     `json:"unknown_trials"`
	FailedTrials     int     `json:"failed_trials"`
	BlockedTrials    int     `json:"blocked_trials"`
	CancelledTrials  int     `json:"cancelled_trials"`
	TimeoutTrials    int     `json:"timeout_trials"`
	Coverage         float64 `json:"coverage"`
	CoverageComplete bool    `json:"coverage_complete"`
	FailReason       string  `json:"fail_reason,omitempty"`
}

// Report is the aggregated benchmark run report (§6.5 + B8).
type Report struct {
	ID                   string         `json:"id"`
	Suite                map[string]any `json:"suite"`
	Status               string         `json:"status"`
	DefinitionSnapshotID string         `json:"definition_snapshot_id"`
	Params               map[string]any `json:"params"`
	Counts               map[string]int `json:"counts"`
	Cost                 struct {
		RunCostTenths   int64 `json:"run_cost_tenths"`
		JudgeCostTenths int64 `json:"judge_cost_tenths"`
		TotalTenths     int64 `json:"total_tenths"`
	} `json:"cost"`
	Configurations   []ConfigReport    `json:"configurations"`
	Trials           []TrialReportView `json:"trials"`
	TrialsNextCursor string            `json:"trials_next_cursor,omitempty"`
	Delta            *CandidateDelta   `json:"delta,omitempty"`
	EnvFingerprint   string            `json:"env_fingerprint,omitempty"`
	FlakyTasks       []string          `json:"flaky_tasks,omitempty"`
	StartedAt        *string           `json:"started_at,omitempty"`
	CompletedAt      *string           `json:"completed_at,omitempty"`
}

// BuildReport aggregates trials and scorer results into the canonical report.
func BuildReport(run BenchmarkRun, suite BenchmarkSuiteRecord, tasks []BenchmarkTaskRecord, trials []BenchmarkTrial, results []ScorerResult) Report {
	rep := Report{
		ID:     run.ID,
		Suite:  map[string]any{"slug": run.SuiteSlug, "name": suite.Name},
		Status: run.Status, DefinitionSnapshotID: run.DefinitionSnapshotID,
		Params: run.Params,
		Counts: map[string]int{
			TrialQueued: 0, TrialRunning: 0, TrialCompleted: 0,
			TrialFailed: 0, TrialBlocked: 0, TrialCancelled: 0,
		},
		Configurations: []ConfigReport{},
		Trials:         []TrialReportView{},
	}
	if rep.Params == nil {
		rep.Params = map[string]any{}
	}
	if fp, ok := rep.Params["env_fingerprint"].(string); ok && strings.TrimSpace(fp) != "" {
		rep.EnvFingerprint = strings.TrimSpace(fp)
	}
	taskSlugByID := make(map[string]string, len(tasks))
	for _, t := range tasks {
		taskSlugByID[t.ID] = t.TaskSlug
	}
	resultsByTrial := make(map[string][]ScorerResult)
	for _, r := range results {
		if r.TrialID != "" {
			resultsByTrial[r.TrialID] = append(resultsByTrial[r.TrialID], r)
		}
	}
	cfgIdx := make(map[string]int)
	perTaskIdx := make(map[string]map[string]int) // cfg -> taskSlug -> index in PerTask

	for _, tr := range trials {
		rep.Counts[tr.Status]++
		rep.Cost.RunCostTenths += tr.CostTenths
		judgeCost := tr.JudgeCostTenths
		if judgeCost == 0 {
			for _, sr := range resultsByTrial[tr.ID] {
				judgeCost += sr.CostTenths
			}
		}
		rep.Cost.JudgeCostTenths += judgeCost
		idx, ok := cfgIdx[tr.ConfigurationName]
		if !ok {
			idx = len(rep.Configurations)
			cfgIdx[tr.ConfigurationName] = idx
			rep.Configurations = append(rep.Configurations, ConfigReport{
				Name: tr.ConfigurationName, Scorers: map[string]ScoreSummary{},
			})
			perTaskIdx[tr.ConfigurationName] = map[string]int{}
		}
		cfg := &rep.Configurations[idx]
		cfg.Trials++
		cfg.Cost.TotalTenths += tr.CostTenths + judgeCost
		if tr.DurationMs != nil {
			cfg.Duration.AvgMs += *tr.DurationMs
		}
		scores := map[string]map[string]any{}
		for _, sr := range resultsByTrial[tr.ID] {
			if sr.ScorerSlug == CorrectnessScorer {
				cfg.Correctness.addResult(sr)
			} else {
				ss := cfg.Scorers[sr.ScorerSlug]
				ss.addResult(sr)
				cfg.Scorers[sr.ScorerSlug] = ss
			}
			entry := map[string]any{"classification": sr.Classification, "score": sr.Score, "passed": sr.Passed}
			if sr.Status != ScorerSucceeded {
				entry["status"] = sr.Status
				entry["error_code"] = sr.ErrorCode
			}
			scores[sr.ScorerSlug] = entry
		}
		_, hasCorrectnessResult := scores[CorrectnessScorer]
		if !hasCorrectnessResult && tr.CorrectnessPassed != nil {
			cfg.Correctness.Scored++
			if *tr.CorrectnessPassed {
				cfg.Correctness.Passed++
			}
			if tr.CorrectnessScore != nil {
				cfg.Correctness.AvgScore += *tr.CorrectnessScore
			}
			scores[CorrectnessScorer] = map[string]any{
				"classification": tr.CorrectnessClass, "score": tr.CorrectnessScore,
				"passed": tr.CorrectnessPassed,
			}
		}
		slug := taskSlugByID[tr.TaskID]
		if slug == "" {
			slug = tr.TaskSlug
		}
		ti, hasTask := perTaskIdx[tr.ConfigurationName][slug]
		if !hasTask {
			ti = len(cfg.PerTask)
			perTaskIdx[tr.ConfigurationName][slug] = ti
			cfg.PerTask = append(cfg.PerTask, PerTaskReport{TaskSlug: slug})
		}
		cfg.PerTask[ti].Trials++
		cfg.PerTask[ti].AvgCostTenths += tr.CostTenths + judgeCost
		cp := (*bool)(nil)
		if hasCorrectnessResult {
			if b, ok := scores[CorrectnessScorer]["passed"].(*bool); ok {
				cp = b
			}
		} else {
			cp = tr.CorrectnessPassed
		}
		if cp != nil {
			cfg.PerTask[ti].correctnessScored++
			if *cp {
				cfg.PerTask[ti].correctnessPassed++
			}
		}
		view := TrialReportView{
			ID: tr.ID, TaskSlug: slug, Configuration: tr.ConfigurationName,
			Repetition: tr.Repetition, Status: tr.Status, RunID: tr.RunID,
			WorkItemID: tr.WorkItemID, CostTenths: tr.CostTenths,
			JudgeCostTenths: judgeCost, CorrectnessPassed: tr.CorrectnessPassed,
			Scores: scores,
		}
		rep.Trials = append(rep.Trials, view)
	}
	rep.Cost.TotalTenths = rep.Cost.RunCostTenths + rep.Cost.JudgeCostTenths
	for i := range rep.Configurations {
		cfg := &rep.Configurations[i]
		cfg.Correctness.finish()
		for slug, ss := range cfg.Scorers {
			ss.finish()
			cfg.Scorers[slug] = ss
		}
		if cfg.Trials > 0 {
			cfg.Cost.AvgTenthsPerTrial = cfg.Cost.TotalTenths / int64(cfg.Trials)
			cfg.Duration.AvgMs = cfg.Duration.AvgMs / int64(cfg.Trials)
		}
		for j := range cfg.PerTask {
			pt := &cfg.PerTask[j]
			if pt.Trials > 0 {
				pt.AvgCostTenths = pt.AvgCostTenths / int64(pt.Trials)
			}
			if pt.correctnessScored > 0 {
				pt.CorrectnessPassRate = math.Round(float64(pt.correctnessPassed)/float64(pt.correctnessScored)*1000) / 1000
			}
			if pt.correctnessScored >= 2 && pt.correctnessPassed > 0 && pt.correctnessPassed < pt.correctnessScored {
				pt.Flaky = true
				cfg.FlakyTasks = append(cfg.FlakyTasks, pt.TaskSlug)
			}
		}
		sort.Strings(cfg.FlakyTasks)
		sort.Slice(cfg.PerTask, func(a, b int) bool { return cfg.PerTask[a].TaskSlug < cfg.PerTask[b].TaskSlug })
	}
	flakyUnion := map[string]struct{}{}
	for _, cfg := range rep.Configurations {
		for _, slug := range cfg.FlakyTasks {
			flakyUnion[slug] = struct{}{}
		}
	}
	for slug := range flakyUnion {
		rep.FlakyTasks = append(rep.FlakyTasks, slug)
	}
	sort.Strings(rep.FlakyTasks)
	if run.StartedAt != nil {
		s := run.StartedAt.UTC().Format("2006-01-02T15:04:05Z")
		rep.StartedAt = &s
	}
	if run.CompletedAt != nil {
		s := run.CompletedAt.UTC().Format("2006-01-02T15:04:05Z")
		rep.CompletedAt = &s
	}
	rep.Delta = ComputeCandidateDelta(rep)
	return rep
}

// ComputeCandidateDelta implements B8 candidate diff mode: compares a "baseline"
// configuration against a "candidate" configuration on the same golden tasks and
// returns delta + regressions[] (tasks passing baseline but failing or not fully
// scored by the candidate). F20-F2: coverage is explicit and fail-closed -
// unknown/failed/blocked/cancelled/timeout or unscored trials make
// CoverageComplete false and never count as a pass.
func ComputeCandidateDelta(rep Report) *CandidateDelta {
	var base, cand *ConfigReport
	for i := range rep.Configurations {
		switch rep.Configurations[i].Name {
		case "baseline":
			base = &rep.Configurations[i]
		case "candidate":
			cand = &rep.Configurations[i]
		}
	}
	if base == nil || cand == nil {
		return nil
	}
	out := &CandidateDelta{
		PassRateDelta:   round3(cand.Correctness.PassRate - base.Correctness.PassRate),
		AvgScoreDelta:   round3(cand.Correctness.AvgScore - base.Correctness.AvgScore),
		CostDeltaTenths: cand.Cost.TotalTenths - base.Cost.TotalTenths,
		DurationDeltaMS: cand.Duration.AvgMs - base.Duration.AvgMs,
		Regressions:     []string{},
	}
	baseCov := configCoverageFor(rep, base)
	candCov := configCoverageFor(rep, cand)
	out.CandidateTrials = candCov.trials
	out.CandidateScored = candCov.scored
	out.UnknownTrials = candCov.unknown
	out.FailedTrials = candCov.failed
	out.BlockedTrials = candCov.blocked
	out.CancelledTrials = candCov.cancelled
	out.TimeoutTrials = candCov.timeout
	expectedTrials := candCov.trials
	if baseCov.trials > expectedTrials {
		expectedTrials = baseCov.trials
	}
	if expectedTrials > 0 {
		out.Coverage = round3(float64(candCov.scored) / float64(expectedTrials))
	}
	out.CoverageComplete = baseCov.complete() && candCov.complete() && candCov.trials >= baseCov.trials
	switch {
	case !baseCov.complete():
		out.FailReason = "baseline_coverage_incomplete"
	case candCov.trials == 0:
		out.FailReason = "coverage_incomplete: no candidate trials"
	case candCov.trials < baseCov.trials:
		out.FailReason = "candidate_coverage_incomplete: missing golden trials"
	case !candCov.complete():
		out.FailReason = "candidate_coverage_incomplete"
	}
	baseTasks := map[string]PerTaskReport{}
	for _, pt := range base.PerTask {
		baseTasks[pt.TaskSlug] = pt
	}
	candTasks := map[string]PerTaskReport{}
	for _, pt := range cand.PerTask {
		candTasks[pt.TaskSlug] = pt
	}
	for slug, bp := range baseTasks {
		if bp.Trials <= 0 || bp.correctnessScored < bp.Trials || bp.CorrectnessPassRate < 0.999 {
			continue
		}
		cp, ok := candTasks[slug]
		if !ok || cp.Trials <= 0 || cp.correctnessScored < cp.Trials || cp.CorrectnessPassRate < 0.999 {
			out.Regressions = append(out.Regressions, slug)
		}
	}
	sort.Strings(out.Regressions)
	return out
}

type coverageCounts struct {
	trials, scored                      int
	unknown, failed, blocked, cancelled int
	timeout                             int
}

func (c coverageCounts) complete() bool {
	return c.trials > 0 && c.scored == c.trials && c.unknown == 0 &&
		c.failed == 0 && c.blocked == 0 && c.cancelled == 0 && c.timeout == 0
}

func configCoverageFor(rep Report, cfg *ConfigReport) coverageCounts {
	c := coverageCounts{}
	views := 0
	for _, tr := range rep.Trials {
		if tr.Configuration != cfg.Name {
			continue
		}
		views++
		c.trials++
		switch tr.Status {
		case TrialCompleted:
			scored, unknown := false, false
			for slug, sc := range tr.Scores {
				if st, _ := sc["status"].(string); st == ScorerUnknown {
					unknown = true
				}
				if slug == CorrectnessScorer && (sc["passed"] != nil || sc["score"] != nil) {
					scored = true
				}
			}
			if tr.CorrectnessPassed != nil {
				scored = true
			}
			switch {
			case unknown:
				c.unknown++
			case scored:
				c.scored++
			default:
				c.unknown++
			}
		case TrialFailed:
			c.failed++
			if trialTimedOut(tr) {
				c.timeout++
			}
		case TrialBlocked:
			c.blocked++
		case TrialCancelled:
			c.cancelled++
		default:
			// queued/running/dispatching or unknown status => incomplete.
			c.failed++
			if trialTimedOut(tr) {
				c.timeout++
			}
		}
	}
	if views == 0 {
		c.trials = cfg.Trials
		for _, pt := range cfg.PerTask {
			c.scored += pt.correctnessScored
		}
		c.unknown = cfg.Correctness.Unknown
	}
	if cfg.Correctness.Unknown > c.unknown {
		c.unknown = cfg.Correctness.Unknown
	}
	return c
}

func trialTimedOut(tr TrialReportView) bool {
	if strings.Contains(strings.ToLower(tr.Status), "timeout") {
		return true
	}
	for _, sc := range tr.Scores {
		if code, _ := sc["error_code"].(string); strings.Contains(strings.ToLower(code), "timeout") {
			return true
		}
	}
	return false
}

func round3(v float64) float64 { return math.Round(v*1000) / 1000 }

func boolPtr(b bool) *bool { return &b }
