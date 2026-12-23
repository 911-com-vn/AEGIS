package metrics

import (
	"math"
	"sort"
	"strings"
	"time"
)

// Compute evaluates every F20 metric group over the UTC [from,to) window.
// Money is derived exclusively from Data.TaskSpend (task_budget, R17).
func Compute(factoryID string, cfg Config, d Data, from, to, asOf time.Time, granularity string) Envelope {
	from, to, asOf = from.UTC(), to.UTC(), asOf.UTC()
	env := Envelope{
		FactoryID:    factoryID,
		Window:       Window{From: from, To: to, Timezone: "UTC", Granularity: granularity},
		AsOf:         asOf,
		Cached:       false,
		Coverage:     Coverage{Notes: []string{"spend_bucketed_by_charge_time"}},
	}
	spend := computeSpend(cfg, d, from, to, granularity)
	env.Spend = spend
	if len(d.TaskSpend) == 0 {
		env.Coverage.Notes = append(env.Coverage.Notes, "no_spend_source")
	}
	workItemCost, workItemHours := attributeWorkItems(d)
	attributed := attributedPRs(d)

	env.Efficiency = computeEfficiency(attributed, workItemCost, workItemHours, from, to)
	env.Productivity = computeProductivity(d, attributed, from, to, asOf)
	env.Scorers = computeScorers(d, from, to)
	env.Autonomy = computeAutonomy(d, attributed, from, to)
	env.Adoption = computeAdoption(cfg, d, attributed, from, to, &env.Coverage)
	env.SelfImprovement = computeSelfImprovement(d, from, to)
	if env.Efficiency.CostPerMergedPRUSD == nil {
		env.Coverage.Notes = append(env.Coverage.Notes, "no_merged_prs")
	}
	if env.Scorers.OverallPassRate == nil {
		env.Coverage.Notes = append(env.Coverage.Notes, "no_scorer_results")
	}
	return env
}

func inWindow(t *time.Time, from, to time.Time) bool {
	return t != nil && !t.Before(from) && t.Before(to)
}

func inWindowTime(t time.Time, from, to time.Time) bool {
	return !t.Before(from) && t.Before(to)
}

func computeSpend(cfg Config, d Data, from, to time.Time, granularity string) SpendMetrics {
	m := SpendMetrics{Series: []SpendSeriesPoint{}}
	benchSet := map[string]bool{}
	for _, id := range d.BenchmarkTaskIDs {
		benchSet[id] = true
	}
	buckets := map[string]*SpendSeriesPoint{}
	var totalTenths, inferenceTenths, computeTenths, backgroundTenths, platformUSD int64
	totalFloatHours := 0.0
	chargedRuns := 0
	for _, s := range d.TaskSpend {
		if !inWindowTime(s.UpdatedAt, from, to) {
			continue
		}
		spent := s.SpentTenths
		runtime := s.RuntimeChargeTenths
		if runtime < 0 {
			runtime = 0
		}
		if runtime > spent {
			runtime = spent
		}
		inference := spent - runtime
		totalTenths += spent
		computeTenths += runtime
		inferenceTenths += inference
		if strings.HasPrefix(s.TaskID, "scor:") || strings.HasPrefix(s.TaskID, "imp:") || benchSet[s.TaskID] {
			backgroundTenths += spent
		}
		hours := float64(s.RuntimeMS) / MSPerHour
		totalFloatHours += hours
		platformUSD += int64(math.Round(hours * cfg.PlatformHourlyRateUSD * 100)) // hundredths of USD
		if runtime > 0 || s.RuntimeMS > 0 {
			chargedRuns++
		}
		key := bucketKey(s.UpdatedAt, granularity)
		pt := buckets[key]
		if pt == nil {
			pt = &SpendSeriesPoint{Bucket: key}
			buckets[key] = pt
		}
		pt.TotalUSD += float64(spent) / TenthsPerUSD
		pt.InferenceUSD += float64(inference) / TenthsPerUSD
		pt.ComputeUSD += float64(runtime) / TenthsPerUSD
		pt.PlatformUSD += hours * cfg.PlatformHourlyRateUSD
	}
	m.TotalUSD = round2(float64(totalTenths) / TenthsPerUSD)
	m.InferenceUSD = round2(float64(inferenceTenths) / TenthsPerUSD)
	m.ComputeUSD = round2(float64(computeTenths) / TenthsPerUSD)
	m.PlatformUSD = round2(float64(platformUSD) / 100)
	m.BackgroundUSD = round2(float64(backgroundTenths) / TenthsPerUSD)
	m.AgentHours = round2(totalFloatHours)
	if chargedRuns > 0 {
		avg := round2(totalFloatHours / float64(chargedRuns))
		m.AgentHoursAvgPerRun = &avg
	}
	keys := make([]string, 0, len(buckets))
	for k := range buckets {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		pt := buckets[k]
		pt.TotalUSD = round2(pt.TotalUSD)
		pt.InferenceUSD = round2(pt.InferenceUSD)
		pt.ComputeUSD = round2(pt.ComputeUSD)
		pt.PlatformUSD = round2(pt.PlatformUSD)
		m.Series = append(m.Series, *pt)
	}
	return m
}

func bucketKey(t time.Time, granularity string) string {
	switch granularity {
	case "week":
		weekday := int(t.Weekday())
		if weekday == 0 {
			weekday = 7
		}
		monday := t.AddDate(0, 0, -(weekday - 1))
		return monday.UTC().Format("2006-01-02")
	case "month":
		return t.UTC().Format("2006-01")
	default:
		return t.UTC().Format("2006-01-02")
	}
}

// attributeWorkItems computes lifetime spend and agent hours per work item,
// splitting evenly across the distinct PRs attributed to that work item.
func attributeWorkItems(d Data) (map[string]float64, map[string]float64) {
	tasksByWI := map[string]map[string]bool{}
	for _, wi := range d.WorkItems {
		if wi.BudgetTaskID != "" {
			if tasksByWI[wi.ID] == nil {
				tasksByWI[wi.ID] = map[string]bool{}
			}
			tasksByWI[wi.ID][wi.BudgetTaskID] = true
		}
	}
	for _, sr := range d.StageRuns {
		if sr.WorkItemID != "" && sr.TaskID != "" {
			if tasksByWI[sr.WorkItemID] == nil {
				tasksByWI[sr.WorkItemID] = map[string]bool{}
			}
			tasksByWI[sr.WorkItemID][sr.TaskID] = true
		}
	}
	for _, pr := range d.PullRequests {
		if pr.WorkItemID != "" {
			if _, ok := tasksByWI[pr.WorkItemID]; !ok {
				tasksByWI[pr.WorkItemID] = map[string]bool{}
			}
		}
	}
	seenPR := map[string]map[string]bool{}
	for _, pr := range d.PullRequests {
		if pr.WorkItemID == "" {
			continue
		}
		if seenPR[pr.WorkItemID] == nil {
			seenPR[pr.WorkItemID] = map[string]bool{}
		}
		key := pr.Repo + "#" + itoa(pr.Number)
		seenPR[pr.WorkItemID][key] = true
	}
	totalByWI := map[string]float64{}
	hoursByWI := map[string]float64{}
	for _, s := range d.TaskSpend {
		for wi, tasks := range tasksByWI {
			if tasks[s.TaskID] {
				totalByWI[wi] += float64(s.SpentTenths) / TenthsPerUSD
				hoursByWI[wi] += float64(s.RuntimeMS) / MSPerHour
			}
		}
	}
	cost := map[string]float64{}
	hours := map[string]float64{}
	for wi, set := range seenPR {
		n := len(set)
		if n == 0 {
			continue
		}
		cost[wi] = totalByWI[wi] / float64(n)
		hours[wi] = hoursByWI[wi] / float64(n)
	}
	return cost, hours
}

func attributedPRs(d Data) []PullRequest {
	out := []PullRequest{}
	for _, pr := range d.PullRequests {
		if pr.WorkItemID != "" {
			out = append(out, pr)
		}
	}
	return out
}

func computeEfficiency(prs []PullRequest, cost, hours map[string]float64, from, to time.Time) EfficiencyMetrics {
	m := EfficiencyMetrics{MostExpensivePRs: []ExpensivePR{}}
	var openedCost, openedHours float64
	merged := 0
	// Spec §5.1: A = attributed cost of PRs OPENED in window (cohort of opened
	// PRs), divided evenly across distinct PRs of each work item; M = attributed
	// PRs MERGED in window.
	for _, pr := range prs {
		if inWindow(pr.OpenedAt, from, to) {
			openedCost += cost[pr.WorkItemID]
			openedHours += hours[pr.WorkItemID]
			m.MostExpensivePRs = append(m.MostExpensivePRs, ExpensivePR{
				PR: pr.Repo + "#" + itoa(pr.Number), URL: pr.URL,
				CostUSD: round2(cost[pr.WorkItemID]), Status: pr.State,
			})
		}
		if inWindow(pr.MergedAt, from, to) {
			merged++
		}
	}
	sort.Slice(m.MostExpensivePRs, func(i, j int) bool {
		if m.MostExpensivePRs[i].CostUSD != m.MostExpensivePRs[j].CostUSD {
			return m.MostExpensivePRs[i].CostUSD > m.MostExpensivePRs[j].CostUSD
		}
		return m.MostExpensivePRs[i].PR < m.MostExpensivePRs[j].PR
	})
	if len(m.MostExpensivePRs) > 5 {
		m.MostExpensivePRs = m.MostExpensivePRs[:5]
	}
	if merged > 0 {
		perPR := round2(openedCost / float64(merged))
		m.CostPerMergedPRUSD = &perPR
		hoursPerPR := round2(openedHours / float64(merged))
		m.AgentHoursPerMergedPR = &hoursPerPR
	}
	if openedCost > 0 {
		perUSD := round2(float64(merged) / (openedCost / 1000))
		m.PRsMergedPerUSD1k = &perUSD
	}
	return m
}

func computeProductivity(d Data, prs []PullRequest, from, to, asOf time.Time) ProductivityMetrics {
	m := ProductivityMetrics{}
	wiCreated := map[string]time.Time{}
	for _, wi := range d.WorkItems {
		wiCreated[wi.ID] = wi.CreatedAt
	}
	reviewWaits, s1, s2, s3, s4 := []float64{}, []float64{}, []float64{}, []float64{}, []float64{}
	merged, reverted := 0, 0
	for _, pr := range prs {
		if inWindow(pr.OpenedAt, from, to) {
			m.PRsOpened++
		}
		if inWindow(pr.MergedAt, from, to) {
			m.PRsShipped++
			merged++
			if pr.RevertedByPR != "" {
				reverted++
			}
		}
		abandoned := pr.State == "closed" && pr.MergedAt == nil && inWindow(pr.ClosedAt, from, to)
		if pr.State == "open" && pr.LastActivityAt != nil && pr.LastActivityAt.Before(asOf.Add(-7*24*time.Hour)) {
			abandoned = true
		}
		if abandoned {
			m.PRsAbandoned++
		}
		if inWindow(pr.OpenedAt, from, to) && pr.FirstHumanReviewAt != nil && pr.OpenedAt != nil {
			wait := pr.FirstHumanReviewAt.Sub(*pr.OpenedAt).Hours()
			reviewWaits = append(reviewWaits, wait)
			s2 = append(s2, wait)
		}
		kickoff := pr.KickoffAt
		if kickoff == nil {
			if t, ok := wiCreated[pr.WorkItemID]; ok && !t.IsZero() {
				kickoff = &t
			}
		}
		if kickoff != nil && inWindow(pr.OpenedAt, from, to) {
			s1 = append(s1, pr.OpenedAt.Sub(*kickoff).Hours())
		}
		if pr.FirstHumanReviewAt != nil && inWindow(pr.MergedAt, from, to) {
			s3 = append(s3, pr.MergedAt.Sub(*pr.FirstHumanReviewAt).Hours())
		}
		if kickoff != nil && inWindow(pr.MergedAt, from, to) {
			s4 = append(s4, pr.MergedAt.Sub(*kickoff).Hours())
		}
	}
	m.MedianFirstReviewWaitHours = medianPtr(reviewWaits)
	m.CycleTime = CycleTime{
		KickoffToPROpenHours:     medianPtr(s1),
		PROpenToFirstReviewHours: medianPtr(s2),
		FirstReviewToMergeHours:  medianPtr(s3),
		KickoffToMergeHours:      medianPtr(s4),
	}
	m.RevertedPRs = reverted
	if merged > 0 {
		rate := round2(float64(reverted) / float64(merged))
		m.RevertRate = &rate
	}
	return m
}

func computeScorers(d Data, from, to time.Time) ScorerMetrics {
	m := ScorerMetrics{ImprovingScorers: []string{}, ByScorer: []ScorerBySlug{}}
	prevFrom := from.Add(-(to.Sub(from)))
	curTotal, curPass := 0, 0
	runs := map[string]bool{}
	bySlug := map[string][2]int{}
	prevSlug := map[string][2]int{}
	for _, r := range d.ScorerResults {
		if !r.IsCurrent || r.Status != "succeeded" {
			continue
		}
		if inWindowTime(r.CompletedAt, from, to) {
			curTotal++
			if r.Passed {
				curPass++
			}
			count := bySlug[r.ScorerSlug]
			count[0]++
			if r.Passed {
				count[1]++
			}
			bySlug[r.ScorerSlug] = count
			if r.RunID != "" {
				runs[r.RunID] = true
			}
		} else if inWindowTime(r.CompletedAt, prevFrom, from) {
			count := prevSlug[r.ScorerSlug]
			count[0]++
			if r.Passed {
				count[1]++
			}
			prevSlug[r.ScorerSlug] = count
		}
	}
	m.ResultsEvaluated = curTotal
	m.RunsEvaluated = len(runs)
	if curTotal > 0 {
		rate := round2(float64(curPass) / float64(curTotal))
		m.OverallPassRate = &rate
	}
	slugs := make([]string, 0, len(bySlug))
	for s := range bySlug {
		slugs = append(slugs, s)
	}
	sort.Strings(slugs)
	lowest := math.Inf(1)
	for _, s := range slugs {
		c := bySlug[s]
		rate := float64(c[1]) / float64(c[0])
		m.ByScorer = append(m.ByScorer, ScorerBySlug{Slug: s, PassRate: round2(rate), Results: c[0]})
		if rate < lowest {
			lowest = rate
			m.LowestScorer = &LowestScorer{Slug: s, PassRate: round2(rate)}
		}
		if prev := prevSlug[s]; prev[0] > 0 && rate > float64(prev[1])/float64(prev[0])+1e-9 {
			m.ImprovingScorers = append(m.ImprovingScorers, s)
		}
	}
	return m
}

func computeAutonomy(d Data, prs []PullRequest, from, to time.Time) AutonomyMetrics {
	m := AutonomyMetrics{}
	mergedPRs := map[string]bool{} // work item ID
	prKeys := map[string]bool{}
	for _, pr := range prs {
		if inWindow(pr.MergedAt, from, to) {
			m.MergedPRs++
			if pr.WorkItemID != "" {
				mergedPRs[pr.WorkItemID] = true
			}
			prKeys[pr.Repo+"#"+itoa(pr.Number)] = true
		}
	}
	touchpoints := map[string]bool{}
	for _, pr := range prs {
		if !inWindow(pr.MergedAt, from, to) {
			continue
		}
		key := pr.Repo + "#" + itoa(pr.Number)
		for _, ev := range pr.Events {
			if ev.ActorType != "human" || (ev.Kind != "review_submitted" && ev.Kind != "comment") {
				continue
			}
			dedupe := key + "|" + ev.DedupeKey
			touchpoints[dedupe] = true
		}
	}
	// NOTE: approval.* audit events are deliberately NOT counted here.
	for _, ev := range d.WorkItemEvents {
		if !mergedPRs[ev.WorkItemID] || ev.ActorType != "human" {
			continue
		}
		if ev.Type != "work_item.message" && ev.Type != "gate.decided" {
			continue
		}
		touchpoints["wi|"+ev.WorkItemID+"|"+ev.Type+"|"+ev.ActorID+"|"+ev.OccurredAt.UTC().Format(time.RFC3339Nano)] = true
	}
	m.TotalHumanTouchpoints = len(touchpoints)
	if m.MergedPRs > 0 {
		v := round2(float64(m.TotalHumanTouchpoints) / float64(m.MergedPRs))
		m.HumanTouchpointsPerMergedPR = &v
	}
	return m
}

func computeAdoption(cfg Config, d Data, attributed []PullRequest, from, to time.Time, cov *Coverage) AdoptionMetrics {
	m := AdoptionMetrics{ByRepo: []AdoptionByRepo{}, Complete: true}
	repos := map[string]bool{}
	for _, r := range cfg.Repos {
		repos[r] = true
	}
	withWebhook := map[string]bool{}
	for _, r := range cfg.ReposWithWebhook {
		withWebhook[r] = true
	}
	repoMerged := map[string]int{}
	for _, pr := range d.PullRequests {
		if !inWindow(pr.MergedAt, from, to) || !repos[pr.Repo] {
			continue
		}
		repoMerged[pr.Repo]++
		m.RepoMergedPRs++
	}
	factoryMerged := map[string]int{}
	for _, pr := range attributed {
		if !inWindow(pr.MergedAt, from, to) || !repos[pr.Repo] {
			continue
		}
		factoryMerged[pr.Repo]++
		m.FactoryMergedPRs++
	}
	for repo, total := range repoMerged {
		m.ByRepo = append(m.ByRepo, AdoptionByRepo{Repo: repo, FactoryPRs: factoryMerged[repo], RepoPRs: total})
		if !withWebhook[repo] {
			m.Complete = false
		}
	}
	sort.Slice(m.ByRepo, func(i, j int) bool { return m.ByRepo[i].Repo < m.ByRepo[j].Repo })
	if !m.Complete {
		cov.Notes = append(cov.Notes, "adoption_partial")
	}
	if m.RepoMergedPRs > 0 {
		v := round2(float64(m.FactoryMergedPRs) / float64(m.RepoMergedPRs))
		m.FactoryShareOfMergedPRs = &v
	} else {
		cov.Notes = append(cov.Notes, "adoption_no_repo_merged_prs")
	}
	return m
}

func computeSelfImprovement(d Data, from, to time.Time) SelfImprovementMetrics {
	m := SelfImprovementMetrics{}
	evaluated, passed, sumGain, gainCount := 0, 0, 0.0, 0
	for _, p := range d.ImprovementProposals {
		if !inWindowTime(p.CreatedAt, from, to) {
			continue
		}
		m.Proposals++
		if p.Status == "pr_opened" || inWindow(p.PROpenedAt, from, to) {
			m.PRsOpened++
		}
		if p.Status == "accepted" && inWindow(p.DecidedAt, from, to) {
			m.Accepted++
			if p.Mode == "definition_pr" {
				m.Merged++
			}
		}
		if p.EvalSummary != nil && p.EvalSummary.Evaluated {
			evaluated++
			if len(p.EvalSummary.Regressions) == 0 && p.EvalSummary.ScoreDelta >= 0 {
				passed++
			}
			sumGain += p.EvalSummary.ScoreDelta
			gainCount++
		}
	}
	if m.Accepted > 0 {
		v := round2(float64(m.Merged) / float64(m.Accepted))
		m.MergeRate = &v
	}
	if evaluated > 0 {
		v := round2(float64(passed) / float64(evaluated))
		m.RegressionGatePassRate = &v
	}
	if gainCount > 0 {
		v := round2(sumGain / float64(gainCount))
		m.AvgScoreGain = &v
	}
	return m
}

func median(values []float64) float64 {
	if len(values) == 0 {
		return 0
	}
	sort.Float64s(values)
	mid := len(values) / 2
	if len(values)%2 == 1 {
		return values[mid]
	}
	return (values[mid-1] + values[mid]) / 2
}

func medianPtr(values []float64) *float64 {
	if len(values) == 0 {
		return nil
	}
	v := round2(median(values))
	return &v
}

func round2(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return math.Round(v*100) / 100
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}
