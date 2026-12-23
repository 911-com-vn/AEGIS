package metrics

import (
	"context"
	"testing"
	"time"
)

func msTime(s string) time.Time {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		panic(err)
	}
	return t.UTC()
}

// TestMetricsSingleSource enforces R17: every USD figure comes from task_budget
// only; scorer_results.cost_tenths is deliberately poisoned in the fixture and
// must never affect any money field.
func TestMetricsSingleSource(t *testing.T) {
	from, to := msTime("2026-12-01T00:00:00Z"), msTime("2026-12-02T00:00:00Z")
	d := Data{
		TaskSpend: []TaskSpend{
			{TaskID: "tsk_1", SpentTenths: 10000, RuntimeChargeTenths: 2000, RuntimeMS: 3_600_000, UpdatedAt: from.Add(time.Hour)},
			{TaskID: "scor:1", SpentTenths: 3000, RuntimeChargeTenths: 1000, RuntimeMS: 1_800_000, UpdatedAt: from.Add(2 * time.Hour)},
			{TaskID: "imp:1", SpentTenths: 2000, RuntimeChargeTenths: 500, RuntimeMS: 900_000, UpdatedAt: from.Add(3 * time.Hour)},
			{TaskID: "tsk_outside", SpentTenths: 99999, RuntimeChargeTenths: 0, RuntimeMS: 0, UpdatedAt: to},
		},
		WorkItems: []WorkItem{{ID: "wi_1", BudgetTaskID: "tsk_1", CreatedAt: from.Add(30 * time.Minute)}},
		ScorerResults: []ScorerResult{
			{ID: "scor_a", ScorerSlug: "test_quality", RunID: "run_1", Passed: true, Status: "succeeded", IsCurrent: true, CompletedAt: from.Add(time.Hour), CostTenths: 99999999},
			{ID: "scor_b", ScorerSlug: "test_quality", RunID: "run_1", Passed: false, Status: "succeeded", IsCurrent: true, CompletedAt: from.Add(2 * time.Hour), CostTenths: 99999999},
		},
	}
	cfg := Config{PlatformHourlyRateUSD: 5.0}
	env := Compute("fac_1", cfg, d, from, to, to, "day")
	// total = (10000 + 3000 + 2000)/1000 = 15.00
	if env.Spend.TotalUSD != 15 || env.Spend.ComputeUSD != 3.5 || env.Spend.InferenceUSD != 11.5 {
		t.Fatalf("spend split wrong: %+v", env.Spend)
	}
	if env.Spend.BackgroundUSD != 5 || env.Spend.PlatformUSD != 8.75 || env.Spend.AgentHours != 1.75 {
		t.Fatalf("background/platform/hours wrong: %+v", env.Spend)
	}
	if env.Spend.AgentHoursAvgPerRun == nil || *env.Spend.AgentHoursAvgPerRun != 0.58 {
		t.Fatalf("avg hours = %v", env.Spend.AgentHoursAvgPerRun)
	}
	if len(env.Spend.Series) != 1 || env.Spend.Series[0].TotalUSD != 15 {
		t.Fatalf("series = %+v", env.Spend.Series)
	}
	if env.Efficiency.CostPerMergedPRUSD != nil {
		t.Fatalf("M=0 must be null, got %v", *env.Efficiency.CostPerMergedPRUSD)
	}
	if env.Scorers.OverallPassRate == nil || *env.Scorers.OverallPassRate != 0.5 || env.Scorers.RunsEvaluated != 1 {
		t.Fatalf("scorers = %+v", env.Scorers)
	}
	foundCostNote := false
	for _, n := range env.Coverage.Notes {
		if n == "spend_bucketed_by_charge_time" {
			foundCostNote = true
		}
	}
	if !foundCostNote {
		t.Fatalf("missing coverage note: %v", env.Coverage.Notes)
	}
}

func TestMetricsSixGroupsAndDORA(t *testing.T) {
	from, to := msTime("2026-12-01T00:00:00Z"), msTime("2026-12-10T00:00:00Z")
	opened, review, merged := msTime("2026-12-02T10:00:00Z"), msTime("2026-12-02T13:00:00Z"), msTime("2026-12-03T10:00:00Z")
	kickoff := msTime("2026-12-02T05:00:00Z")
	pr := PullRequest{
		ID: "pr_1", Repo: "acme/app", Number: 12, URL: "https://github.com/acme/app/pull/12",
		State: "merged", WorkItemID: "wi_1", HeadBranch: "aegis/wi_wi_1",
		KickoffAt: &kickoff, OpenedAt: &opened, FirstHumanReviewAt: &review,
		MergedAt: &merged, LastActivityAt: &merged,
		Events: []PREvent{
			{DedupeKey: "d1|review_submitted|1", Kind: "review_submitted", Actor: "alice", ActorType: "human", OccurredAt: review},
			{DedupeKey: "d1|comment|2", Kind: "comment", Actor: "alice", ActorType: "human", OccurredAt: review.Add(time.Minute)},
		},
	}
	d := Data{
		TaskSpend: []TaskSpend{
			{TaskID: "tsk_1", SpentTenths: 20000, RuntimeChargeTenths: 4000, RuntimeMS: 7_200_000, UpdatedAt: opened},
		},
		WorkItems:      []WorkItem{{ID: "wi_1", BudgetTaskID: "tsk_1", CreatedAt: kickoff}},
		PullRequests:   []PullRequest{pr, {ID: "pr_other", Repo: "acme/app", Number: 99, State: "merged", MergedAt: &merged}},
		WorkItemEvents: []WorkItemEvent{{WorkItemID: "wi_1", Type: "work_item.message", ActorType: "human", ActorID: "usr_alice", OccurredAt: opened}},
		ScorerResults: []ScorerResult{
			{ID: "scor_1", ScorerSlug: "test_quality", RunID: "run_1", Passed: true, Status: "succeeded", IsCurrent: true, CompletedAt: merged},
		},
		ImprovementProposals: []ImprovementProposal{{ID: "imp_1", Status: "accepted", Mode: "definition_pr", CreatedAt: opened, DecidedAt: &merged,
			EvalSummary: &ImprovementEval{ScoreDelta: 0.1, Evaluated: true}}},
	}
	cfg := Config{Repos: []string{"acme/app"}, ReposWithWebhook: []string{"acme/app"}}
	env := Compute("fac_1", cfg, d, from, to, to.Add(time.Hour), "day")
	// A=20.00 (opened cohort), M=1 -> cost per merged PR = 20
	if env.Efficiency.CostPerMergedPRUSD == nil || *env.Efficiency.CostPerMergedPRUSD != 20 {
		t.Fatalf("efficiency = %+v", env.Efficiency)
	}
	if env.Efficiency.PRsMergedPerUSD1k == nil || *env.Efficiency.PRsMergedPerUSD1k != 50 {
		t.Fatalf("prs per 1k = %+v", env.Efficiency.PRsMergedPerUSD1k)
	}
	if env.Productivity.PRsOpened != 1 || env.Productivity.PRsShipped != 1 || env.Productivity.MedianFirstReviewWaitHours == nil || *env.Productivity.MedianFirstReviewWaitHours != 3 {
		t.Fatalf("productivity = %+v", env.Productivity)
	}
	ct := env.Productivity.CycleTime
	if ct.KickoffToPROpenHours == nil || *ct.KickoffToPROpenHours != 5 ||
		ct.PROpenToFirstReviewHours == nil || *ct.PROpenToFirstReviewHours != 3 ||
		ct.FirstReviewToMergeHours == nil || *ct.FirstReviewToMergeHours != 21 ||
		ct.KickoffToMergeHours == nil || *ct.KickoffToMergeHours != 29 {
		t.Fatalf("DORA cycle time wrong: %+v", ct)
	}
	// 2 PR event touchpoints + 1 work item message = 3 distinct human touchpoints
	if env.Autonomy.TotalHumanTouchpoints != 3 || env.Autonomy.HumanTouchpointsPerMergedPR == nil || *env.Autonomy.HumanTouchpointsPerMergedPR != 3 {
		t.Fatalf("autonomy = %+v", env.Autonomy)
	}
	if !env.Adoption.Complete || env.Adoption.FactoryMergedPRs != 1 || env.Adoption.RepoMergedPRs != 2 ||
		env.Adoption.FactoryShareOfMergedPRs == nil || *env.Adoption.FactoryShareOfMergedPRs != 0.5 {
		t.Fatalf("adoption = %+v", env.Adoption)
	}
	if env.SelfImprovement.Proposals != 1 || env.SelfImprovement.Accepted != 1 || env.SelfImprovement.Merged != 1 ||
		env.SelfImprovement.AvgScoreGain == nil || *env.SelfImprovement.AvgScoreGain != 0.1 {
		t.Fatalf("self improvement = %+v", env.SelfImprovement)
	}
	// Partial adoption coverage must be flagged.
	cfg.ReposWithWebhook = nil
	partial := Compute("fac_1", cfg, d, from, to, to, "day")
	if partial.Adoption.Complete {
		t.Fatal("adoption must be incomplete without webhook coverage")
	}
	noteFound := false
	for _, n := range partial.Coverage.Notes {
		if n == "adoption_partial" {
			noteFound = true
		}
	}
	if !noteFound {
		t.Fatalf("missing adoption_partial note: %v", partial.Coverage.Notes)
	}
}

func TestPRProjectionIdempotentAndActors(t *testing.T) {
	now := msTime("2026-12-01T12:00:00Z")
	pr := PullRequest{Repo: "acme/app", Number: 7, Events: []PREvent{}}
	agents := []string{"aegis-agent"}
	if !ApplyPREvent(&pr, PREvent{DedupeKey: "d1", Kind: "review_requested", Actor: "bot[bot]", OccurredAt: now}, agents) {
		t.Fatal("first event not applied")
	}
	if ApplyPREvent(&pr, PREvent{DedupeKey: "d1", Kind: "review_requested", Actor: "bot[bot]", OccurredAt: now}, agents) {
		t.Fatal("duplicate event applied")
	}
	ApplyPREvent(&pr, PREvent{DedupeKey: "d2", Kind: "review_submitted", Actor: "dependabot[bot]", OccurredAt: now.Add(time.Hour)}, agents)
	ApplyPREvent(&pr, PREvent{DedupeKey: "d3", Kind: "review_submitted", Actor: "aegis-agent", OccurredAt: now.Add(2 * time.Hour)}, agents)
	if pr.FirstHumanReviewAt != nil {
		t.Fatalf("bot/agent review must not set first_human_review_at: %v", pr.FirstHumanReviewAt)
	}
	ApplyPREvent(&pr, PREvent{DedupeKey: "d4", Kind: "review_submitted", Actor: "alice", OccurredAt: now.Add(3 * time.Hour)}, agents)
	if pr.FirstHumanReviewAt == nil || !pr.FirstHumanReviewAt.Equal(now.Add(3*time.Hour)) {
		t.Fatalf("first_human_review_at = %v", pr.FirstHumanReviewAt)
	}
	if ClassifyActor("aegis-agent", "User", agents) != "agent" || ClassifyActor("gh-bot", "Bot", nil) != "bot" || ClassifyActor("alice", "User", agents) != "human" {
		t.Fatal("actor classification wrong")
	}
	upserted, created := UpsertPRLink([]PullRequest{pr}, PRLinkInput{Repo: "acme/app", Number: 7, WorkItemID: "wi_1"}, now)
	if created || upserted.WorkItemID != "wi_1" {
		t.Fatalf("upsert pr_link wrong: %+v created=%v", upserted, created)
	}
	orig := PullRequest{ID: "pr_1", Repo: "acme/app", Number: 1, Title: "Add feature", MergeCommitSHA: "abcdef1234567890", MergedAt: &now}
	rev := PullRequest{ID: "pr_2", Repo: "acme/app", Number: 2, Title: `Revert "Add feature"`, MergedAt: &now}
	if id, _ := DetectRevert(rev, []PullRequest{orig}, "This reverts commit abcdef1"); id != "acme/app#1" {
		t.Fatalf("revert not detected: %q", id)
	}
}

func TestSnapshotTTLAndRefresh(t *testing.T) {
	from, to := msTime("2026-12-01T00:00:00Z"), msTime("2026-12-02T00:00:00Z")
	now := msTime("2026-12-02T12:00:00Z")
	svc := NewService(StaticSource{}, NewMemorySnapshotStore())
	svc.Now = func() time.Time { return now }
	ctx := context.Background()
	first, err := svc.Get(ctx, "fac_1", from, to, "day", false)
	if err != nil || first.Cached {
		t.Fatalf("first = %+v err=%v", first, err)
	}
	svc.Now = func() time.Time { return now.Add(10 * time.Minute) }
	second, err := svc.Get(ctx, "fac_1", from, to, "day", false)
	if err != nil || !second.Cached {
		t.Fatalf("second should hit 15m TTL cache: cached=%v err=%v", second.Cached, err)
	}
	// First refresh allowed (last compute was 10m ago); immediate second -> throttled.
	refreshed, err := svc.Get(ctx, "fac_1", from, to, "day", true)
	if err != nil || refreshed.Cached {
		t.Fatalf("first refresh = %+v err=%v", refreshed, err)
	}
	_, err = svc.Get(ctx, "fac_1", from, to, "day", true)
	if err != ErrRefreshThrottled {
		t.Fatalf("want ErrRefreshThrottled, got %v", err)
	}
	svc.Now = func() time.Time { return now.Add(12 * time.Minute) }
	third, err := svc.Get(ctx, "fac_1", from, to, "day", true)
	if err != nil || third.Cached {
		t.Fatalf("refresh after throttle window should recompute: %+v err=%v", third, err)
	}
	if err := ValidateWindow(to, from, "day"); err != ErrBadRange {
		t.Fatalf("from>to: %v", err)
	}
	if err := ValidateWindow(from, from.Add(367*24*time.Hour), "day"); err != ErrRangeTooLarge {
		t.Fatalf(">366d: %v", err)
	}
	if err := ValidateWindow(from, to, "year"); err != ErrBadGranularity {
		t.Fatalf("bad granularity: %v", err)
	}
}
