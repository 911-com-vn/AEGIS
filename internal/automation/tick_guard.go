package automation

import "sync/atomic"

// F17-Δ7 #24: Prevents overlapping scheduler ticks (adapted from Orca
// `automation-tick-overrun.test.ts`).

type TickGuard struct {
	running atomic.Bool
}

func (g *TickGuard) Run(fn func()) (ran bool) {
	if !g.running.CompareAndSwap(false, true) {
		return false
	}
	defer g.running.Store(false)
	fn()
	return true
}
