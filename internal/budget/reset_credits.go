package budget

import "time"

// F17-Δ9 #14: Codex / provider reset-credits tracker.

type ResetCreditWindow struct {
	AccountID    string    `json:"account_id"`
	CreditsLeft  float64   `json:"credits_left"`
	ResetAt      time.Time `json:"reset_at"`
}

func HasUsableResetCredit(w ResetCreditWindow, minReserve float64, now time.Time) bool {
	if !w.ResetAt.IsZero() && now.After(w.ResetAt) {
		return true
	}
	return w.CreditsLeft > minReserve
}
