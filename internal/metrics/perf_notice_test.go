package metrics

import (
	"testing"
	"time"
)

func TestEvaluatePerfNotice(t *testing.T) {
	if !EvaluatePerfNotice("db.query", 250*time.Millisecond, 100*time.Millisecond).Exceeded {
		t.Fatal("expected exceeded")
	}
	if EvaluatePerfNotice("db.query", 50*time.Millisecond, 100*time.Millisecond).Exceeded {
		t.Fatal("must not exceed")
	}
}
