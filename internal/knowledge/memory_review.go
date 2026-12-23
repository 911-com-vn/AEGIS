package knowledge

import (
	"sort"
	"time"
)

// F17-Δ5 #12: Background Memory Review & LRU Curation
// (mirrors OpenBot agent/memory-review.ts).

const (
	MemoryReviewTurnThreshold = 20
	MemoryReviewIdleThreshold = 15 * time.Minute
)

type ReviewInput struct {
	TurnsSinceReview int
	IdleDuration     time.Duration
	ChatReset        bool
	SideThreadClosed bool
	IsRoutineRun     bool
	IsChannelNoise   bool
}

func ShouldTriggerMemoryReview(in ReviewInput) (bool, string) {
	if in.IsRoutineRun || in.IsChannelNoise {
		return false, "excluded_source"
	}
	if in.ChatReset {
		return true, "chat_reset"
	}
	if in.SideThreadClosed && in.TurnsSinceReview > 0 {
		return true, "side_thread_closed"
	}
	if in.TurnsSinceReview >= MemoryReviewTurnThreshold {
		return true, "turn_threshold"
	}
	if in.TurnsSinceReview > 0 && in.IdleDuration >= MemoryReviewIdleThreshold {
		return true, "idle_threshold"
	}
	return false, "not_due"
}

type MemoryRecord struct {
	ID         string
	Locked     bool
	UserSaved  bool
	LastUsedAt time.Time
	UpdatedAt  time.Time
	Archived   bool
}

// CurateLRUMemories archives least-recently-used non-locked agent memories
// until the active count is at most maxActive.
func CurateLRUMemories(items []MemoryRecord, maxActive int) (kept []MemoryRecord, archived []MemoryRecord) {
	if maxActive <= 0 {
		maxActive = 1
	}
	var active []MemoryRecord
	for _, it := range items {
		if it.Archived {
			archived = append(archived, it)
		} else {
			active = append(active, it)
		}
	}
	if len(active) <= maxActive {
		return active, archived
	}
	// Sort eviction candidates: unlocked agent-saved oldest first.
	candidates := make([]MemoryRecord, len(active))
	copy(candidates, active)
	sort.SliceStable(candidates, func(i, j int) bool {
		a, b := candidates[i], candidates[j]
		if a.Locked != b.Locked {
			return !a.Locked
		}
		if a.UserSaved != b.UserSaved {
			return !a.UserSaved
		}
		at, bt := a.LastUsedAt, b.LastUsedAt
		if at.IsZero() {
			at = a.UpdatedAt
		}
		if bt.IsZero() {
			bt = b.UpdatedAt
		}
		return at.Before(bt)
	})
	toArchive := len(active) - maxActive
	for _, c := range candidates {
		if toArchive > 0 && !c.Locked {
			c.Archived = true
			archived = append(archived, c)
			toArchive--
			continue
		}
		kept = append(kept, c)
	}
	return kept, archived
}
