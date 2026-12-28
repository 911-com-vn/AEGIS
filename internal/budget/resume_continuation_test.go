package budget

import (
	"testing"
	"time"
)

func TestEvaluateBudgetResume(t *testing.T) {
	now := time.Now().UTC()
	if d := EvaluateBudgetResume(500, 500, &now); d.CanResume {
		t.Fatalf("expected false when headroom is 0, got %+v", d)
	}
	if d := EvaluateBudgetResume(500, 1000, &now); !d.CanResume || d.HeadroomTenths != 500 {
		t.Fatalf("expected resume with 500 tenths headroom, got %+v", d)
	}
	if d := EvaluateBudgetResume(100, 1000, nil); d.CanResume {
		t.Fatalf("expected false when item was not budget held")
	}
}
