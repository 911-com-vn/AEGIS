package queue

import (
	"testing"
	"time"
)

func TestTurnSlotsPrioritizesHumansOverAutomation(t *testing.T) {
	t0 := time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)
	heads := map[string]TurnCandidate{
		"auto_old":   {Lane: "auto_old", IsHuman: false, CreatedAt: t0},
		"human_new":  {Lane: "human_new", IsHuman: true, CreatedAt: t0.Add(5 * time.Minute)},
		"auto_newer": {Lane: "auto_newer", IsHuman: false, CreatedAt: t0.Add(1 * time.Minute)},
	}
	slots := &TurnSlots{
		Limit:     1,
		Lanes:     func() []string { return []string{"auto_old", "human_new", "auto_newer"} },
		IsRunning: func(string) bool { return false },
		IsWaiting: func(string) bool { return true },
		Head: func(lane string) (TurnCandidate, bool) {
			c, ok := heads[lane]
			return c, ok
		},
	}

	if !slots.MayStart("human_new") {
		t.Fatal("human_new should preempt older automation lanes")
	}
	if slots.MayStart("auto_old") {
		t.Fatal("auto_old must wait behind human_new when limit=1")
	}

	// With 2 free slots, human_new AND oldest automation lane may start.
	slots.Limit = 2
	if !slots.MayStart("auto_old") {
		t.Fatal("auto_old should start with 2 free slots")
	}
	if slots.MayStart("auto_newer") {
		t.Fatal("auto_newer must wait behind human_new and auto_old")
	}
}
