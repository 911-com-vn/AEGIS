package automation

import (
	"hash/fnv"
	"time"
)

// F17-Δ6 #23: Deterministic schedule spread jitter prevents hundreds of cron
// automations from stampeding at :00, while `once` waits fire at exact deadline
// (adapted from Orca `automation-due-runs.ts`).

func ScheduleSpreadDuration(automationID, occurrence string, isOnce bool, maxSpread time.Duration) time.Duration {
	if isOnce || maxSpread <= 0 {
		return 0
	}
	h := fnv.New64a()
	_, _ = h.Write([]byte(automationID))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(occurrence))
	return time.Duration(h.Sum64() % uint64(maxSpread))
}

func IsScheduleDue(scheduledAt, now time.Time, automationID, occurrence string, isOnce bool, maxSpread time.Duration) bool {
	if scheduledAt.After(now) {
		return false
	}
	if isOnce {
		return true
	}
	return !scheduledAt.Add(ScheduleSpreadDuration(automationID, occurrence, false, maxSpread)).After(now)
}
