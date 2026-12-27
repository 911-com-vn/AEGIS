package queue

import (
	"testing"
	"time"
)

func TestDispatchOrder_FourTierPriorityAndProvenance(t *testing.T) {
	if got := ClassifyDispatchTier("human", 0, false); got != TierPerson {
		t.Fatalf("expected TierPerson, got %d", got)
	}
	if got := ClassifyDispatchTier("human", 1, true); got != TierPerson {
		t.Fatalf("clean loop continuation should retain TierPerson, got %d", got)
	}
	if got := ClassifyDispatchTier("human", 1, false); got != TierRecovery {
		t.Fatalf("failure retry should drop to TierRecovery, got %d", got)
	}
	if got := ClassifyDispatchTier("human", 2, false); got != TierRecoveryBacklog {
		t.Fatalf("second failure retry should drop to TierRecoveryBacklog, got %d", got)
	}

	now := time.Now().UTC()
	picked, reason, ok := SelectNextQueuedRun([]QueuedRunCandidate{
		{RunID: "run_rec", Tier: TierRecovery, EnqueuedAt: now.Add(-10 * time.Minute)},
		{RunID: "run_auto", Tier: TierWork, EnqueuedAt: now.Add(-5 * time.Minute)},
		{RunID: "run_human", Tier: TierPerson, PersonDirect: true, EnqueuedAt: now.Add(-1 * time.Minute)},
	}, now, 1, DispatchFairnessOptions{})
	if !ok || picked.RunID != "run_human" || reason != "tier_priority" {
		t.Fatalf("expected run_human first, got %+v (%s)", picked, reason)
	}
}

func TestDispatchOrder_AgingSharePreventsStarvation(t *testing.T) {
	now := time.Now().UTC()
	picked, reason, ok := SelectNextQueuedRun([]QueuedRunCandidate{
		{RunID: "run_new_hi", Tier: TierPerson, InProgress: true, TaskPriority: 0, EnqueuedAt: now.Add(-1 * time.Minute)},
		{RunID: "run_aged", Tier: TierPerson, InProgress: false, TaskPriority: 3, EnqueuedAt: now.Add(-75 * time.Minute)},
	}, now, 4, DispatchFairnessOptions{})
	if !ok || picked.RunID != "run_aged" || reason != "aging_fairness_share" {
		t.Fatalf("expected aged run promoted on 4th slot, got %+v (%s)", picked, reason)
	}
}

func TestDispatchOrder_RecoveryShareYieldsToPersonDirect(t *testing.T) {
	now := time.Now().UTC()
	// Without PersonDirect: recovery gets 4th slot ahead of automation work.
	picked, reason, ok := SelectNextQueuedRun([]QueuedRunCandidate{
		{RunID: "run_work", Tier: TierWork, EnqueuedAt: now.Add(-2 * time.Minute)},
		{RunID: "run_rec", Tier: TierRecovery, EnqueuedAt: now.Add(-1 * time.Minute)},
	}, now, 4, DispatchFairnessOptions{})
	if !ok || picked.RunID != "run_rec" || reason != "recovery_fairness_share" {
		t.Fatalf("expected recovery share when no PersonDirect ready, got %+v (%s)", picked, reason)
	}

	// With PersonDirect: PersonDirect still wins on 4th slot.
	picked2, _, ok2 := SelectNextQueuedRun([]QueuedRunCandidate{
		{RunID: "run_human", Tier: TierPerson, PersonDirect: true, EnqueuedAt: now.Add(-1 * time.Minute)},
		{RunID: "run_rec", Tier: TierRecovery, EnqueuedAt: now.Add(-1 * time.Minute)},
	}, now, 4, DispatchFairnessOptions{})
	if !ok2 || picked2.RunID != "run_human" {
		t.Fatalf("expected PersonDirect to hold recovery share, got %+v", picked2)
	}
}
