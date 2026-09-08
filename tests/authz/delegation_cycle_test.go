// T5 — delegation cycle rejected on 3rd occurrence.
package authz_test

import (
	"context"
	"errors"
	"testing"

	"github.com/aegis/aegis/internal/budget"
)

func TestDelegationCycleRejected(t *testing.T) {
	cd := budget.NewInMemoryCycleDetector()
	fp := budget.Fingerprint{NodeID: "n1", Engine: "gpt-4o", TaskID: "task_cycle"}
	prompt := "Hello world"
	if err := cd.Register(context.Background(), fp, prompt); err != nil {
		t.Fatalf("1st: %v", err)
	}
	if err := cd.Register(context.Background(), fp, prompt); err != nil {
		t.Fatalf("2nd: %v", err)
	}
	err := cd.Register(context.Background(), fp, prompt)
	if !errors.Is(err, budget.ErrCycleDetected) {
		t.Errorf("3rd: got %v want ErrCycleDetected", err)
	}
}

func TestNormalizeStripsFillerWords(t *testing.T) {
	// The filler list (a|an|the|of|in|on|at|to|for|and|or|is|are|be) is
	// stripped; punctuation and case are preserved at this stage.
	got := budget.NormalizePrompt("Hello, the WORLD of AEGIS")
	want := "hello, world aegis"
	if got != want {
		t.Errorf("normalize: got %q want %q", got, want)
	}
}

func TestCycleDetectorFillerVariationsCollide(t *testing.T) {
	cd := budget.NewInMemoryCycleDetector()
	fp := budget.Fingerprint{NodeID: "n1", Engine: "engine", TaskID: "task_variations"}
	body1 := "the quick fox"
	body2 := "quick fox"
	body3 := "quick the fox"
	for i, b := range []string{body1, body2, body3} {
		if err := cd.Register(context.Background(), fp, b); err != nil {
			if i == 2 && errors.Is(err, budget.ErrCycleDetected) { return }
			t.Fatalf("register %d: %v", i+1, err)
		}
	}
	t.Fatal("expected 3rd filler-equivalent variation to trigger cycle")
}
