package budget

import (
	"context"
	"errors"
	"testing"
)

func TestNormalizePrompt(t *testing.T) {
	// per spec §F6.4 normalize = lowercase + collapse whitespace +
	// remove filler words. Punctuation is preserved.
	got := NormalizePrompt("  Hello,   WORLD!  ")
	if got != "hello, world!" {
		t.Errorf("normalize: got %q want %q", got, "hello, world!")
	}
}

func TestNormalizeStripsFiller(t *testing.T) {
	if got := NormalizePrompt("The quick brown fox jumps over the lazy dog"); got != "quick brown fox jumps over lazy dog" {
		t.Errorf("normalize filler: got %q", got)
	}
}

func TestCycleDetectorRejects3rd(t *testing.T) {
	cd := NewInMemoryCycleDetector()
	fp := Fingerprint{NodeID: "n1", Engine: "gpt-4o", TaskID: "t1"}
	body := "Hello"
	if err := cd.Register(context.Background(), fp, NormalizePrompt(body)); err != nil {
		t.Fatalf("1st: %v", err)
	}
	if err := cd.Register(context.Background(), fp, body); err != nil {
		t.Fatalf("2nd: %v", err)
	}
	err := cd.Register(context.Background(), fp, body)
	if !errors.Is(err, ErrCycleDetected) {
		t.Errorf("3rd: got %v want ErrCycleDetected", err)
	}
}

func TestCycleDetectorAllowsDifferentTasks(t *testing.T) {
	cd := NewInMemoryCycleDetector()
	fp := Fingerprint{NodeID: "n1", Engine: "gpt-4o", TaskID: "tA"}
	_ = cd.Register(context.Background(), fp, "x")
	if err := cd.Register(context.Background(), Fingerprint{NodeID: "n1", Engine: "gpt-4o", TaskID: "tB"}, "x"); err != nil {
		t.Errorf("different task should pass: %v", err)
	}
}

func TestCycleDetectorNormalizedMatchesAcrossFillerVariations(t *testing.T) {
	cd := NewInMemoryCycleDetector()
	fp := Fingerprint{NodeID: "n1", Engine: "gpt-4o", TaskID: "t_same"}
	body1 := "Hello the world"
	body2 := "hello world"
	body3 := "the hello world"
	for i, b := range []string{body1, body2, body3} {
		if err := cd.Register(context.Background(), fp, b); err != nil {
			if i == 2 && errors.Is(err, ErrCycleDetected) {
				return // success
			}
			t.Fatalf("register %d: %v", i+1, err)
		}
	}
	t.Fatal("expected 3rd normalization-equivalent to trigger cycle")
}
