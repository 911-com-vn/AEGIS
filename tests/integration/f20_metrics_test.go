// tests/integration/f20_metrics_test.go — F20 metrics single-source golden
// (load-bearing rule R28), six groups, snapshot TTL/refresh and PR projection.
package integration

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/factory/metrics"
)

func f20Time(s string) time.Time {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		panic(err)
	}
	return t.UTC()
}

// TestF20MetricsSingleSourceGolden enforces R28: task_budget is the sole money
// source; scorer_results.cost_tenths is poisoned and must not leak into spend.
func TestF20MetricsSingleSourceGolden(t *testing.T) {
	f := f20NewFixture(t)
	to := f20Time("2026-12-10T00:00:00Z")
	opened, review, merged := f20Time("2026-12-02T10:00:00Z"), f20Time("2026-12-02T13:00:00Z"), f20Time("2026-12-03T10:00:00Z")
	kickoff := f20Time("2026-12-02T05:00:00Z")
	data := metrics.Data{
		TaskSpend: []metrics.TaskSpend{
			{TaskID: "tsk_1", SpentTenths: 20000, RuntimeChargeTenths: 4000, RuntimeMS: 7_200_000, UpdatedAt: opened},
			{TaskID: "scor:1", SpentTenths: 3000, RuntimeChargeTenths: 1000, RuntimeMS: 1_800_000, UpdatedAt: opened.Add(time.Hour)},
			{TaskID: "imp:1", SpentTenths: 2000, RuntimeChargeTenths: 0, RuntimeMS: 0, UpdatedAt: opened.Add(2 * time.Hour)},
			{TaskID: "tsk_after", SpentTenths: 999999, RuntimeChargeTenths: 0, RuntimeMS: 0, UpdatedAt: to},
		},
		WorkItems: []metrics.WorkItem{{ID: "wi_f20_1", BudgetTaskID: "tsk_1", CreatedAt: kickoff}},
		PullRequests: []metrics.PullRequest{
			{
				ID: "pr_1", Repo: "acme/app", Number: 12, URL: "https://github.com/acme/app/pull/12",
				State: "merged", WorkItemID: "wi_f20_1", KickoffAt: &kickoff, OpenedAt: &opened,
				FirstHumanReviewAt: &review, MergedAt: &merged, LastActivityAt: &merged,
				Events: []metrics.PREvent{
					{DedupeKey: "d1|review_submitted|alice", Kind: "review_submitted", Actor: "alice", ActorType: "human", OccurredAt: review},
					{DedupeKey: "d1|comment|alice", Kind: "comment", Actor: "alice", ActorType: "human", OccurredAt: review.Add(time.Minute)},
				},
			},
			{ID: "pr_other", Repo: "acme/app", Number: 99, State: "merged", MergedAt: &merged},
		},
		WorkItemEvents: []metrics.WorkItemEvent{
			{WorkItemID: "wi_f20_1", Type: "work_item.message", ActorType: "human", ActorID: "usr_f20_admin", OccurredAt: opened},
		},
		ScorerResults: []metrics.ScorerResult{
			{ID: "scor_1", ScorerSlug: "test_quality", RunID: "run_1", Passed: true, Status: "succeeded", IsCurrent: true, CompletedAt: merged, CostTenths: 99999999},
			{ID: "scor_2", ScorerSlug: "test_quality", RunID: "run_1", Passed: false, Status: "succeeded", IsCurrent: true, CompletedAt: merged, CostTenths: 99999999},
		},
		ImprovementProposals: []metrics.ImprovementProposal{
			{ID: "imp_1", Status: "accepted", Mode: "definition_pr", CreatedAt: opened, DecidedAt: &merged,
				EvalSummary: &metrics.ImprovementEval{ScoreDelta: 0.12, Evaluated: true}},
		},
	}
	svc := metrics.NewService(metrics.StaticSource{Data: data, Cfg: metrics.Config{
		PlatformHourlyRateUSD: 5, Repos: []string{"acme/app"}, ReposWithWebhook: []string{"acme/app"},
	}}, metrics.NewMemorySnapshotStore())
	svc.Now = func() time.Time { return merged.Add(time.Hour) }
	svc.IDGen = f20NextULID
	f.deps.Metrics = svc
	f20RebuildRoutes(f)

	token := f20Token(t, f, f20HumanAdmin(f20WorkspaceA))
	query := "/api/v1/factories/" + f20FactoryA + "/metrics?from=2026-12-01&to=2026-12-10&granularity=day"
	status, body := f20Do(t, f.app, http.MethodGet, query, token, nil)
	if status != http.StatusOK {
		t.Fatalf("metrics status=%d body=%s", status, body)
	}
	var env metrics.Envelope
	if err := json.Unmarshal(body, &env); err != nil {
		t.Fatal(err)
	}
	// Golden spend: (20000+3000+2000)/1000 = 25.00; compute=5.00; inference=20.00
	if env.Spend.TotalUSD != 25 || env.Spend.ComputeUSD != 5 || env.Spend.InferenceUSD != 20 || env.Spend.BackgroundUSD != 5 {
		t.Fatalf("R28 spend golden wrong: %+v", env.Spend)
	}
	if env.Spend.PlatformUSD != 12.5 || env.Spend.AgentHours != 2.5 {
		t.Fatalf("platform/hours wrong: %+v", env.Spend)
	}
	if env.Efficiency.CostPerMergedPRUSD == nil || *env.Efficiency.CostPerMergedPRUSD != 20 {
		t.Fatalf("efficiency wrong: %+v", env.Efficiency)
	}
	if env.Productivity.MedianFirstReviewWaitHours == nil || *env.Productivity.MedianFirstReviewWaitHours != 3 {
		t.Fatalf("review wait wrong: %+v", env.Productivity)
	}
	if env.Productivity.CycleTime.KickoffToMergeHours == nil || *env.Productivity.CycleTime.KickoffToMergeHours != 29 {
		t.Fatalf("DORA kickoff->merge wrong: %+v", env.Productivity.CycleTime)
	}
	if env.Autonomy.TotalHumanTouchpoints != 3 || !env.Adoption.Complete ||
		env.Adoption.FactoryShareOfMergedPRs == nil || *env.Adoption.FactoryShareOfMergedPRs != 0.5 {
		t.Fatalf("autonomy/adoption wrong: %+v %+v", env.Autonomy, env.Adoption)
	}
	if env.Scorers.OverallPassRate == nil || *env.Scorers.OverallPassRate != 0.5 {
		t.Fatalf("scorers wrong: %+v", env.Scorers)
	}
	if env.SelfImprovement.Merged != 1 || env.SelfImprovement.AvgScoreGain == nil || *env.SelfImprovement.AvgScoreGain != 0.12 {
		t.Fatalf("self_improvement wrong: %+v", env.SelfImprovement)
	}
	// Snapshot TTL: second GET must be cached.
	status, body = f20Do(t, f.app, http.MethodGet, query, token, nil)
	if status != http.StatusOK {
		t.Fatalf("cached metrics status=%d", status)
	}
	var cached metrics.Envelope
	_ = json.Unmarshal(body, &cached)
	if !cached.Cached {
		t.Fatal("fresh snapshot within 15m TTL should be cached")
	}
	// refresh=1 allowed after >60s from initial compute; immediate second refresh -> 429.
	svc.Now = func() time.Time { return merged.Add(2 * time.Hour) }
	_, _ = f20Do(t, f.app, http.MethodGet, query+"&refresh=1", token, nil)
	status, body = f20Do(t, f.app, http.MethodGet, query+"&refresh=1", token, nil)
	if status != http.StatusTooManyRequests || !strings.Contains(string(body), "metrics.refresh_throttled") {
		t.Fatalf("refresh throttle status=%d body=%s", status, body)
	}
}

func TestF20MetricsWindowValidationAndNulls(t *testing.T) {
	f := f20NewFixture(t)
	token := f20Token(t, f, f20HumanAdmin(f20WorkspaceA))
	base := "/api/v1/factories/" + f20FactoryA + "/metrics"
	for _, tc := range []struct {
		query string
		want  int
	}{
		{"?from=2026-12-10&to=2026-12-01", http.StatusBadRequest},
		{"?from=2025-01-01&to=2026-12-01", http.StatusUnprocessableEntity},
		{"?granularity=year", http.StatusUnprocessableEntity},
	} {
		status, _ := f20Do(t, f.app, http.MethodGet, base+tc.query, token, nil)
		if status != tc.want {
			t.Errorf("%s: status=%d want=%d", tc.query, status, tc.want)
		}
	}
	status, body := f20Do(t, f.app, http.MethodGet, base+"?from=2026-12-01&to=2026-12-02", token, nil)
	if status != http.StatusOK {
		t.Fatalf("empty metrics status=%d body=%s", status, body)
	}
	var env metrics.Envelope
	_ = json.Unmarshal(body, &env)
	if env.Efficiency.CostPerMergedPRUSD != nil || env.Productivity.RevertRate != nil || env.Scorers.OverallPassRate != nil {
		t.Fatalf("undefined metrics must be null: %+v", env)
	}
	found := false
	for _, n := range env.Coverage.Notes {
		if n == "no_spend_source" || n == "no_merged_prs" {
			found = true
		}
	}
	if !found {
		t.Fatalf("missing coverage notes: %v", env.Coverage.Notes)
	}
}
