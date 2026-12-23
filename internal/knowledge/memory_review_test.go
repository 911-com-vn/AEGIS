package knowledge

import (
	"testing"
	"time"
)

func TestShouldTriggerMemoryReview(t *testing.T) {
	if ok, _ := ShouldTriggerMemoryReview(ReviewInput{TurnsSinceReview: 25, IsRoutineRun: true}); ok {
		t.Fatal("routine run must be excluded")
	}
	if ok, why := ShouldTriggerMemoryReview(ReviewInput{TurnsSinceReview: 20}); !ok || why != "turn_threshold" {
		t.Fatalf("expected turn_threshold, got %v %q", ok, why)
	}
	if ok, why := ShouldTriggerMemoryReview(ReviewInput{TurnsSinceReview: 2, IdleDuration: 15 * time.Minute}); !ok || why != "idle_threshold" {
		t.Fatalf("expected idle_threshold, got %v %q", ok, why)
	}
	if ok, why := ShouldTriggerMemoryReview(ReviewInput{ChatReset: true}); !ok || why != "chat_reset" {
		t.Fatalf("expected chat_reset, got %v %q", ok, why)
	}
}

func TestCurateLRUMemoriesPreservesLockedAndUserSaved(t *testing.T) {
	t0 := time.Now().Add(-time.Hour)
	items := []MemoryRecord{
		{ID: "locked_old", Locked: true, LastUsedAt: t0},
		{ID: "agent_old", Locked: false, UserSaved: false, LastUsedAt: t0},
		{ID: "user_old", Locked: false, UserSaved: true, LastUsedAt: t0.Add(time.Minute)},
		{ID: "agent_new", Locked: false, UserSaved: false, LastUsedAt: t0.Add(10 * time.Minute)},
	}
	kept, arch := CurateLRUMemories(items, 3)
	if len(kept) != 3 || len(arch) != 1 || arch[0].ID != "agent_old" {
		t.Fatalf("kept=%+v arch=%+v", kept, arch)
	}
}
