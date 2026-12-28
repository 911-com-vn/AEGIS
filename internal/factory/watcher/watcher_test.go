package watcher

import (
	"errors"
	"testing"
)

func TestWatcher4StepLadderAndFailClosedAutoAct(t *testing.T) {
	base := MetricSnapshot{ErrorRate: 0.002, LatencyP95MS: 100, ThroughputRPM: 100}
	spike := MetricSnapshot{ErrorRate: 0.035, LatencyP95MS: 280, ThroughputRPM: 40}

	// Step 1: Watch -> alert only
	w := Watch{ID: "w1", RiskLevel: "low", TouchedPaths: []string{"docs/guide.md"}, BaselineMetrics: base}
	r1 := EvaluateSample(Policy{AutonomyLevel: LevelWatch}, w, spike)
	if !r1.AnomalyDetected || r1.NextStatus != "alert" || r1.ShouldAutoUndo {
		t.Fatalf("watch step unexpected: %+v", r1)
	}

	// Step 2: Explain -> explained
	r2 := EvaluateSample(Policy{AutonomyLevel: LevelExplain}, w, spike)
	if r2.NextStatus != "explained" || r2.ShouldAutoUndo {
		t.Fatalf("explain step unexpected: %+v", r2)
	}

	// Step 3: Suggest -> undo_suggested
	r3 := EvaluateSample(Policy{AutonomyLevel: LevelSuggest}, w, spike)
	if r3.NextStatus != "undo_suggested" || r3.ShouldAutoUndo {
		t.Fatalf("suggest step unexpected: %+v", r3)
	}

	// Step 4: Act on low-risk docs -> undo_executed
	r4 := EvaluateSample(Policy{AutonomyLevel: LevelAct}, w, spike)
	if r4.NextStatus != "undo_executed" || !r4.ShouldAutoUndo {
		t.Fatalf("act step on low-risk unexpected: %+v", r4)
	}

	// Safety lock: Act on money/auth/migrations path MUST downgrade to undo_suggested
	moneyWatch := Watch{ID: "w2", RiskLevel: "low", TouchedPaths: []string{"internal/billing/charge.go"}, BaselineMetrics: base}
	rMoney := EvaluateSample(Policy{AutonomyLevel: LevelAct}, moneyWatch, spike)
	if rMoney.ShouldAutoUndo || rMoney.NextStatus != "undo_suggested" {
		t.Fatalf("expected money path to block auto-act, got %+v", rMoney)
	}

	// Safety lock: Kill switch MUST block auto-act even for low-risk docs
	rKill := EvaluateSample(Policy{AutonomyLevel: LevelAct, KillSwitchEnabled: true}, w, spike)
	if rKill.ShouldAutoUndo || rKill.NextStatus != "undo_suggested" {
		t.Fatalf("expected kill switch to block auto-act, got %+v", rKill)
	}
	if !errors.Is(CanAutoAct(Policy{AutonomyLevel: LevelAct, KillSwitchEnabled: true}, w), ErrKillSwitchActive) {
		t.Fatalf("expected ErrKillSwitchActive")
	}

	// Promotion gate: 9/10 explain agreement required
	next, ok, _ := CanPromoteToNextLevel(Policy{AutonomyLevel: LevelExplain, ExplainAgreements: 8, ExplainTotal: 10})
	if next != LevelSuggest || ok {
		t.Fatalf("expected 8/10 to be ineligible for promotion")
	}
	next, ok, _ = CanPromoteToNextLevel(Policy{AutonomyLevel: LevelExplain, ExplainAgreements: 9, ExplainTotal: 10})
	if next != LevelSuggest || !ok {
		t.Fatalf("expected 9/10 to be eligible for promotion")
	}
}
