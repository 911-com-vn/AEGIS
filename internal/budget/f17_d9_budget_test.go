package budget

import (
	"testing"
	"time"
)

func TestResetCreditsAndMediaGate(t *testing.T) {
	now := time.Now()
	if !HasUsableResetCredit(ResetCreditWindow{CreditsLeft: 5, ResetAt: now.Add(time.Hour)}, 2, now) {
		t.Fatal("expected usable credit")
	}
	if err := CheckMediaCreditGate(100, 150); err == nil {
		t.Fatal("expected insufficient media credits error")
	}
	if err := CheckMediaCreditGate(200, 150); err != nil {
		t.Fatalf("expected allowed: %v", err)
	}
}
