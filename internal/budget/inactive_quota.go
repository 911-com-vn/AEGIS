package budget

// F17-Δ7 #13: Evaluate inactive provider/Codex account homes before switching
// so a switch never lands on an already-exhausted account (adapted from Orca
// `rate-limits/inactive-codex-accounts.ts`).

type InactiveAccountStatus struct {
	AccountID  string
	Usable     bool
	MaxUsedPct float64
	ResetsAt   int64
}

func RankInactiveAccounts(candidates []AccountCandidate, activeAccountID string, nowSec int64) []InactiveAccountStatus {
	var out []InactiveAccountStatus
	for _, c := range candidates {
		if c.AccountID == "" || c.AccountID == activeAccountID {
			continue
		}
		worst := DeriveMostConstrainedWindow(append([]UsageWindow(nil), derefWindows(windowsOf(c))...))
		maxUsed := 0.0
		var reset int64
		if worst != nil {
			maxUsed = usedNow(worst, nowSec)
			reset = worst.ResetsAt
		}
		out = append(out, InactiveAccountStatus{
			AccountID:  c.AccountID,
			Usable:     isAccountUsable(c, nowSec),
			MaxUsedPct: maxUsed,
			ResetsAt:   reset,
		})
	}
	return out
}

func derefWindows(ws []*UsageWindow) []UsageWindow {
	out := make([]UsageWindow, 0, len(ws))
	for _, w := range ws {
		if w != nil {
			out = append(out, *w)
		}
	}
	return out
}
