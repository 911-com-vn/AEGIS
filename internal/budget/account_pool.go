package budget

import "math"

const (
	shortWindowMinutes   = 24 * 60
	shortBufferPercent   = 15.0
	longBufferPercent    = 5.0
	defaultBufferPercent = 10.0
	sameResetSeconds     = 10 * 60
	unreadRoomPercent    = 50.0
)

// UsageWindow represents a provider rate-limit / quota window.
type UsageWindow struct {
	UsedPercent        float64
	WindowDurationMins int   // 0 when unknown
	ResetsAt           int64 // unix seconds, 0 when unknown
}

// AccountCandidate is one credential/account eligible for selection.
type AccountCandidate struct {
	AccountID string
	Primary   *UsageWindow
	Secondary *UsageWindow
}

func bufferPercent(w *UsageWindow) float64 {
	if w == nil || w.WindowDurationMins <= 0 {
		return defaultBufferPercent
	}
	if w.WindowDurationMins <= shortWindowMinutes {
		return shortBufferPercent
	}
	return longBufferPercent
}

func usedNow(w *UsageWindow, nowSec int64) float64 {
	if w.ResetsAt > 0 && w.ResetsAt <= nowSec {
		return 0
	}
	return w.UsedPercent
}

func windowsOf(c AccountCandidate) []*UsageWindow {
	var ws []*UsageWindow
	if c.Primary != nil {
		ws = append(ws, c.Primary)
	}
	if c.Secondary != nil {
		ws = append(ws, c.Secondary)
	}
	return ws
}

func isAccountUsable(c AccountCandidate, nowSec int64) bool {
	for _, w := range windowsOf(c) {
		if usedNow(w, nowSec) >= 100-bufferPercent(w) {
			return false
		}
	}
	return true
}

func longestReset(c AccountCandidate, nowSec int64) int64 {
	var best int64
	bestDur := -1
	for _, w := range windowsOf(c) {
		if w.ResetsAt <= nowSec {
			continue
		}
		if w.WindowDurationMins > bestDur {
			bestDur = w.WindowDurationMins
			best = w.ResetsAt
		}
	}
	return best
}

func roomLeft(c AccountCandidate, nowSec int64) (float64, bool) {
	ws := windowsOf(c)
	if len(ws) == 0 {
		return 0, false
	}
	minRoom := math.Inf(1)
	for _, w := range ws {
		r := 100 - bufferPercent(w) - usedNow(w, nowSec)
		if r < minRoom {
			minRoom = r
		}
	}
	return minRoom, true
}

func leastUsedAccount(candidates []AccountCandidate, current string, nowSec int64) string {
	best := candidates[0]
	maxUsed := func(c AccountCandidate) float64 {
		m := 0.0
		for _, w := range windowsOf(c) {
			if u := usedNow(w, nowSec); u > m {
				m = u
			}
		}
		return m
	}
	bestU := maxUsed(best)
	for _, c := range candidates[1:] {
		u := maxUsed(c)
		if u < bestU || (u == bestU && c.AccountID == current) {
			best = c
			bestU = u
		}
	}
	return best.AccountID
}

// PickAccount selects the best usable account by earliest reset of its longest
// window (keeping `current` within a 10m tie margin). Adapted from OpenBot
// `src/backend/agent/provider-account-pool.ts` (F17-Δ4 #8).
func PickAccount(candidates []AccountCandidate, current string, nowSec int64, openOnly bool) string {
	if len(candidates) == 0 {
		return ""
	}
	var open []AccountCandidate
	for _, c := range candidates {
		if isAccountUsable(c, nowSec) {
			open = append(open, c)
		}
	}
	if len(open) == 0 {
		if openOnly {
			return ""
		}
		return leastUsedAccount(candidates, current, nowSec)
	}
	best := open[0]
	bestRank := longestReset(best, nowSec)
	if bestRank == 0 {
		bestRank = math.MaxInt64
	}
	for _, c := range open[1:] {
		r := longestReset(c, nowSec)
		if r == 0 {
			r = math.MaxInt64
		}
		if r == bestRank || (r != math.MaxInt64 && bestRank != math.MaxInt64 && math.Abs(float64(r-bestRank)) < sameResetSeconds) {
			if c.AccountID == current {
				best = c
				bestRank = r
			}
			continue
		}
		if r < bestRank {
			best = c
			bestRank = r
		}
	}
	return best.AccountID
}

// PickSpreadAccount balances concurrent runs across usable accounts by
// `roomLeft / (activeRuns + 1)` (F17-Δ4 #8).
func PickSpreadAccount(candidates []AccountCandidate, current string, nowSec int64, activeOn func(accountID string) int, openOnly bool) string {
	if len(candidates) == 0 {
		return ""
	}
	var open []AccountCandidate
	for _, c := range candidates {
		if isAccountUsable(c, nowSec) {
			open = append(open, c)
		}
	}
	if len(open) == 0 {
		if openOnly {
			return ""
		}
		return leastUsedAccount(candidates, current, nowSec)
	}
	sum, count := 0.0, 0
	for _, c := range open {
		if r, ok := roomLeft(c, nowSec); ok {
			sum += r
			count++
		}
	}
	unreadRoom := unreadRoomPercent
	if count > 0 {
		unreadRoom = sum / float64(count)
	}
	score := func(c AccountCandidate) float64 {
		room, ok := roomLeft(c, nowSec)
		if !ok {
			room = unreadRoom
		}
		active := 0
		if activeOn != nil {
			active = activeOn(c.AccountID)
		}
		return room / float64(active+1)
	}
	best := open[0]
	bestScore := score(best)
	for _, c := range open[1:] {
		if sc := score(c); sc > bestScore {
			best = c
			bestScore = sc
		}
	}
	return best.AccountID
}
