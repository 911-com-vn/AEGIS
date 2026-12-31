package decision

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestNodeEvaluatorsAllFiveOpsAndSovereignGuard(t *testing.T) {
	var lastInput string
	var mode string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req CreateDecisionRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		lastInput, _ = req.Input.(string)
		var ans map[string]Answer
		switch mode {
		case "rank":
			ans = map[string]Answer{
				"rel_0": {Type: QuestionTypeScore, Score: 1.0, Confidence: 0.85},
				"rel_1": {Type: QuestionTypeScore, Score: 3.0, Confidence: 0.95},
			}
		case "triage_infra":
			ans = map[string]Answer{
				"failure_category": {Type: QuestionTypeChoice, Choice: string(VerifyCatInfraEnvError), Confidence: 0.94},
				"should_retry":     {Type: QuestionTypeNoul, Noul: 0.08, Confidence: 0.92},
			}
		case "perm":
			ans = map[string]Answer{
				"risk_level": {Type: QuestionTypeChoice, Choice: "destructive", Confidence: 0.96},
				"urgent":     {Type: QuestionTypeNoul, Noul: 0.92, Confidence: 0.91},
			}
		case "proof_missing":
			ans = map[string]Answer{
				"proof_matches_task":      {Type: QuestionTypeNoul, Noul: 0.12, Confidence: 0.95},
				"has_repro_test":          {Type: QuestionTypeNoul, Noul: 0.05, Confidence: 0.94},
				"touches_forbidden_scope": {Type: QuestionTypeNoul, Noul: 0.02, Confidence: 0.95},
			}
		case "tier_easy":
			ans = map[string]Answer{
				"tier": {Type: QuestionTypeChoice, Choice: "easy", Confidence: 0.93},
			}
		}
		_ = json.NewEncoder(w).Encode(CreateDecisionResponse{
			Answers: ans,
			Usage:   Usage{TotalInputTokens: 1200},
		})
	}))
	defer srv.Close()

	cli := NewClient(Config{
		Enabled:       true,
		Provider:      "gemini",
		Model:         DefaultModel,
		Endpoint:      srv.URL,
		APIKey:        "test-key",
		Timeout:       2 * time.Second,
		AllowLoopback: true,
	})

	// 1. RankNodeCandidates + sovereign fallback + secret redaction
	mode = "rank"
	cands := []RerankCandidate{
		{ID: "docs/readme.md", Source: "repo", Text: "docs"},
		{ID: "internal/router/auth.go", Source: "repo", Text: "token=sk-ant-api03-AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"},
	}
	if sov := cli.RankNodeCandidates(context.Background(), true, "auth bug", cands, 1); sov.Source != "fallback" {
		t.Fatalf("expected sovereign fallback, got %+v", sov)
	}
	ranked := cli.RankNodeCandidates(context.Background(), false, "auth bug", cands, 1)
	if len(ranked.Items) != 1 || ranked.Items[0].ID != "internal/router/auth.go" || ranked.Items[0].Score != 1.0 {
		t.Fatalf("unexpected rank result: %+v", ranked)
	}
	if strings.Contains(lastInput, "sk-ant-api03-") {
		t.Fatalf("secret leaked in rank input")
	}

	// 2. TriageNodeFailure high-confidence infra error sets AbortEarly=true
	mode = "triage_infra"
	tr := cli.TriageNodeFailure(context.Background(), false, "docker build", 1, "no space left on device")
	if tr.Category != VerifyCatInfraEnvError || !tr.AbortEarly || tr.ShouldRetry {
		t.Fatalf("expected AbortEarly on infra error, got %+v", tr)
	}

	// 3. TriageNodePermission detects destructive + urgent
	mode = "perm"
	pm := cli.TriageNodePermission(context.Background(), false, "rm -rf /", "execute", `{"cmd":"rm -rf /"}`)
	if pm.RiskLevel != "destructive" || !pm.Urgent {
		t.Fatalf("expected destructive+urgent, got %+v", pm)
	}

	// 4. VerifyNodeProof flags missing proof when prob < 0.35 and conf >= 0.90
	mode = "proof_missing"
	pr := cli.VerifyNodeProof(context.Background(), false, "fix panic with test", "1 file changed", "no tests run", "done")
	if !pr.NeedsFollowup || pr.Reason != "missing_proof_or_unverified_fix" {
		t.Fatalf("expected NeedsFollowup, got %+v", pr)
	}

	// 5. ClassifyACPTurnTier sets ConfidentDowngrade on easy with conf >= 0.90
	mode = "tier_easy"
	tier := cli.ClassifyACPTurnTier(context.Background(), false, "fix typo in README.md")
	if tier.Tier != "easy" || !tier.ConfidentDowngrade {
		t.Fatalf("expected confident easy downgrade, got %+v", tier)
	}

	// Verify all 5 low-cardinality evaluator labels recorded in SnapshotStats
	stats := cli.SnapshotStats()
	seen := map[string]bool{}
	for _, ev := range stats.ByEvaluator {
		seen[ev.Evaluator] = true
	}
	for _, want := range []string{"node_rank_candidates", "node_triage_failure", "node_permission_triage", "node_proof_gate", "acp_model_tier"} {
		if !seen[want] {
			t.Fatalf("missing evaluator %q in stats: %+v", want, stats.ByEvaluator)
		}
	}
}
