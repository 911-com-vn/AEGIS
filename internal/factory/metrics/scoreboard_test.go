package metrics

import (
	"testing"
	"time"
)

func TestComputeScoreboardExposesCheapModelTrap(t *testing.T) {
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	k1 := now.Add(-24 * time.Hour)
	m1 := now
	k2 := now.Add(-48 * time.Hour)
	m2 := now

	// Replicate Shubh Jain Page 14 Cheap Model Trap:
	// Careful model: $6 AI * 30 = $180 AI, 27/30 merged, ~15 min review/PR -> lower cost/merged
	// Cheap model: $2 AI * 30 = $60 AI, 10/30 merged, ~15 min review/PR -> higher cost/merged ($51 vs ~$23)
	var samples []ModelAttemptSample
	for i := 0; i < 30; i++ {
		samples = append(samples, ModelAttemptSample{
			Engine:             "claude",
			Model:              "careful-v1",
			Merged:             i < 27,
			AISpendTenths:      6000, // $6.00
			HumanReviewMinutes: 7.5,  // $15 @ $120/hr
		})
		samples = append(samples, ModelAttemptSample{
			Engine:             "opencode",
			Model:              "cheap-v1",
			Merged:             i < 10,
			AISpendTenths:      2000, // $2.00
			HumanReviewMinutes: 7.5,  // $15 @ $120/hr
		})
	}

	res := ComputeScoreboard(ScoreboardInput{
		TotalStarted:       60,
		TotalAISpendTenths: 240_000, // $240
		HumanReviewMinutes: 450,     // $900
		PRs: []PullRequest{
			{ID: "pr1", Title: "fix cart", KickoffAt: &k1, MergedAt: &m1, HumanTouchpoints: 1},
			{ID: "pr2", Title: "update auth login", KickoffAt: &k2, MergedAt: &m2, HumanTouchpoints: 4, RevertedByPR: "#99"},
		},
		ModelSamples: samples,
		Config:       ScoreboardConfig{HumanReviewHourlyUSD: 120},
	})

	if res.MergedCount != 2 || res.UndoneCriticalCount != 1 {
		t.Fatalf("unexpected counts: merged=%d undone_crit=%d", res.MergedCount, res.UndoneCriticalCount)
	}
	if len(res.ByModel) != 2 {
		t.Fatalf("expected 2 models, got %d", len(res.ByModel))
	}
	if res.ByModel[0].Model != "careful-v1" {
		t.Fatalf("expected careful-v1 to rank #1 on true cost/merged, got %+v", res.ByModel)
	}
	if !res.ByModel[1].CheapModelWarning {
		t.Fatalf("expected CheapModelWarning=true on cheap-v1, got %+v", res.ByModel[1])
	}
	if res.ByModel[0].CostPerMergedUSD >= res.ByModel[1].CostPerMergedUSD {
		t.Fatalf("expected careful-v1 ($%.2f) < cheap-v1 ($%.2f)", res.ByModel[0].CostPerMergedUSD, res.ByModel[1].CostPerMergedUSD)
	}
}
