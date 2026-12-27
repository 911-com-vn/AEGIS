package queue

import (
	"sort"
	"strings"
	"time"
)

// 4-tier dispatch priority (Paperclip Wave 4 adoption).
// Lower tier number = higher priority.
const (
	TierPerson          = 1 // human-requested run or subtask of a human-created tree
	TierWork            = 2 // scheduled automation / webhook routine / agent-initiated work
	TierRecovery        = 3 // first system recovery wake / watchdog review / transient retry
	TierRecoveryBacklog = 4 // subsequent retries or older recovery backlog

	DefaultOldestDispatchShare   = 4
	DefaultRecoveryDispatchShare = 4
	DefaultQueueAgingThreshold   = 60 * time.Minute
)

// QueuedRunCandidate describes one queued run competing for a freed node slot.
type QueuedRunCandidate struct {
	RunID         string
	Tier          int // 1..4 (TierPerson..TierRecoveryBacklog)
	PersonDirect  bool
	InProgress    bool
	TaskPriority  int // lower = higher priority (0=critical, 1=high, 2=normal, 3=low)
	EnqueuedAt    time.Time
}

// DispatchFairnessOptions configures aging and recovery fairness shares.
type DispatchFairnessOptions struct {
	OldestShare    int
	RecoveryShare  int
	AgingThreshold time.Duration
}

func (o DispatchFairnessOptions) normalized() DispatchFairnessOptions {
	if o.OldestShare <= 0 {
		o.OldestShare = DefaultOldestDispatchShare
	}
	if o.RecoveryShare <= 0 {
		o.RecoveryShare = DefaultRecoveryDispatchShare
	}
	if o.AgingThreshold <= 0 {
		o.AgingThreshold = DefaultQueueAgingThreshold
	}
	return o
}

// ClassifyDispatchTier assigns one of the 4 dispatch tiers from run provenance.
// A clean tool-loop continuation (not a failure retry) keeps its task's tier;
// failure retries and system recovery wakes drop to TierRecovery / TierRecoveryBacklog.
func ClassifyDispatchTier(originSource string, retryCount int, isCleanLoopContinuation bool) int {
	src := strings.ToLower(strings.TrimSpace(originSource))
	if retryCount > 0 && !isCleanLoopContinuation {
		if retryCount >= 2 {
			return TierRecoveryBacklog
		}
		return TierRecovery
	}
	switch src {
	case "human", "person", "followup", "steer", "person_tree":
		return TierPerson
	case "recovery", "orphan", "watchdog":
		if retryCount >= 1 {
			return TierRecoveryBacklog
		}
		return TierRecovery
	default:
		return TierWork
	}
}

func compareWithinTier(a, b QueuedRunCandidate) bool {
	if a.InProgress != b.InProgress {
		return a.InProgress
	}
	if a.TaskPriority != b.TaskPriority {
		return a.TaskPriority < b.TaskPriority
	}
	if !a.EnqueuedAt.Equal(b.EnqueuedAt) {
		return a.EnqueuedAt.Before(b.EnqueuedAt)
	}
	return a.RunID < b.RunID
}

// SelectNextQueuedRun picks the next queued run using Paperclip's 4-tier
// dispatch order with aging and recovery fairness bounds:
//   - Every OldestShare-th dispatch promotes the oldest candidate waiting past
//     AgingThreshold (preferring TierPerson if any aged person run exists).
//   - Every RecoveryShare-th dispatch promotes a recovery candidate unless a
//     PersonDirect run is ready.
//   - Otherwise picks lowest Tier -> InProgress -> TaskPriority -> oldest EnqueuedAt.
func SelectNextQueuedRun(
	candidates []QueuedRunCandidate,
	now time.Time,
	dispatchSeq uint64,
	opts DispatchFairnessOptions,
) (QueuedRunCandidate, string, bool) {
	if len(candidates) == 0 {
		return QueuedRunCandidate{}, "", false
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	cfg := opts.normalized()
	list := append([]QueuedRunCandidate(nil), candidates...)

	// 1. Oldest-run aging share (every Nth start).
	if dispatchSeq > 0 && dispatchSeq%uint64(cfg.OldestShare) == 0 {
		var agedPerson, agedAny []QueuedRunCandidate
		for _, c := range list {
			if !c.EnqueuedAt.IsZero() && now.Sub(c.EnqueuedAt) >= cfg.AgingThreshold {
				agedAny = append(agedAny, c)
				if c.Tier == TierPerson {
					agedPerson = append(agedPerson, c)
				}
			}
		}
		pool := agedPerson
		if len(pool) == 0 {
			pool = agedAny
		}
		if len(pool) > 0 {
			sort.Slice(pool, func(i, j int) bool {
				if !pool[i].EnqueuedAt.Equal(pool[j].EnqueuedAt) {
					return pool[i].EnqueuedAt.Before(pool[j].EnqueuedAt)
				}
				return pool[i].RunID < pool[j].RunID
			})
			return pool[0], "aging_fairness_share", true
		}
	}

	// 2. Recovery share (every Nth start, held only while a PersonDirect run is ready).
	if dispatchSeq > 0 && dispatchSeq%uint64(cfg.RecoveryShare) == 0 {
		hasPersonDirect := false
		var recoveries []QueuedRunCandidate
		for _, c := range list {
			if c.PersonDirect {
				hasPersonDirect = true
			}
			if c.Tier >= TierRecovery {
				recoveries = append(recoveries, c)
			}
		}
		if !hasPersonDirect && len(recoveries) > 0 {
			sort.Slice(recoveries, func(i, j int) bool {
				if recoveries[i].Tier != recoveries[j].Tier {
					return recoveries[i].Tier < recoveries[j].Tier
				}
				return compareWithinTier(recoveries[i], recoveries[j])
			})
			return recoveries[0], "recovery_fairness_share", true
		}
	}

	// 3. Standard 4-tier priority order.
	sort.Slice(list, func(i, j int) bool {
		ti, tj := list[i].Tier, list[j].Tier
		if ti <= 0 {
			ti = TierWork
		}
		if tj <= 0 {
			tj = TierWork
		}
		if ti != tj {
			return ti < tj
		}
		return compareWithinTier(list[i], list[j])
	})
	return list[0], "tier_priority", true
}
