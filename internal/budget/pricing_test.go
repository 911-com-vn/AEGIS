package budget

import (
	"math"
	"testing"
)

func TestModelPricingAndBackgroundTier(t *testing.T) {
	cost, ok := EstimateCostUSD("sonnet", 1_000_000, 100_000)
	if !ok || math.Abs(cost-4.5) > 1e-9 {
		t.Fatalf("expected 4.5, got %v (ok=%v)", cost, ok)
	}
	if _, ok := EstimateCostUSD("unknown-model", 100, 100); ok {
		t.Fatal("unknown model should return ok=false")
	}
	if m := PickBackgroundModel("claude"); m != "haiku" {
		t.Fatalf("claude background=%q want haiku", m)
	}
	if m := PickBackgroundModel("opencode"); m != "opencode-go/deepseek-v4.1-flash" {
		t.Fatalf("opencode background=%q", m)
	}
}
