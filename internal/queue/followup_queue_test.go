package queue

import (
	"path/filepath"
	"testing"
)

func TestFollowupQueueCrashSafeFIFO(t *testing.T) {
	p := filepath.Join(t.TempDir(), "followups.json")
	q, err := NewFollowupQueue(p)
	if err != nil {
		t.Fatalf("new: %v", err)
	}
	_ = q.Enqueue(FollowupItem{ID: "1", RunID: "r1", Text: "first"})
	_ = q.Enqueue(FollowupItem{ID: "2", RunID: "r1", Text: "second"})
	_ = q.Enqueue(FollowupItem{ID: "3", RunID: "r1", Text: "third"})
	_, _ = q.Cancel("r1", "2")
	_ = q.SetPaused("r1", true)

	// Reload from disk to simulate restart.
	q2, err := NewFollowupQueue(p)
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	if _, ok, _ := q2.Next("r1"); ok {
		t.Fatal("paused queue must not dequeue")
	}
	_ = q2.SetPaused("r1", false)
	it1, ok, _ := q2.Next("r1")
	if !ok || it1.ID != "1" {
		t.Fatalf("got %+v ok=%v", it1, ok)
	}
	it2, ok, _ := q2.Next("r1")
	if !ok || it2.ID != "3" {
		t.Fatalf("got %+v ok=%v", it2, ok)
	}
}
