package cluster

import (
	"fmt"
	"testing"
	"time"
)

func TestClosedRunWriteFenceBoundedMemory(t *testing.T) {
	f := &ClosedRunWriteFence{maxPerGen: 100, cur: make(map[string]struct{})}
	for i := 0; i < 350; i++ {
		id := fmt.Sprintf("run_%04d", i)
		f.Close(id)
		if f.AllowWrite(id) {
			t.Fatalf("newly closed %s must be fenced", id)
		}
	}
	if got := f.Len(); got > 200 {
		t.Fatalf("ClosedRunWriteFence.Len() = %d, want <= 200", got)
	}
	for i := 250; i < 350; i++ {
		if f.AllowWrite(fmt.Sprintf("run_%04d", i)) {
			t.Fatalf("recent closed run_%04d unexpectedly allowed", i)
		}
	}
}

func TestIdempotencyStorePrunesExpired(t *testing.T) {
	s := NewIdempotencyStore()
	base := time.Date(2026, 12, 28, 0, 0, 0, 0, time.UTC)
	for i := 0; i < maxIdempotencyEntries+100; i++ {
		s.Claim(fmt.Sprintf("k_%d", i), base, time.Minute)
	}
	if !s.Claim("fresh", base.Add(2*time.Minute), time.Minute) {
		t.Fatal("fresh key should claim")
	}
	s.mu.Lock()
	n := len(s.seen)
	s.mu.Unlock()
	if n != 1 {
		t.Fatalf("expected expired keys pruned leaving 1, got %d", n)
	}
}

func TestPostgresRunStoreCacheBoundedAndCachedRecord(t *testing.T) {
	s := &PostgresRunStore{last: map[string]lastWritten{}}
	now := time.Now()
	for i := 0; i < maxCachedRunStates; i++ {
		st := RunRunning
		if i < 5 {
			st = RunCompleted
		}
		s.last[fmt.Sprintf("run_%d", i)] = lastWritten{status: st, cachedAt: now.Add(time.Duration(i) * time.Millisecond)}
	}
	s.mu.Lock()
	s.recordLastLocked(RunRecord{RunID: "run_hot", WorkspaceID: "ws_1", Status: RunCancelled})
	n := len(s.last)
	s.mu.Unlock()
	if n > maxCachedRunStates {
		t.Fatalf("expected cache bounded <= %d, got %d", maxCachedRunStates, n)
	}
	rec, ok := s.CachedRecord("run_hot", 2*time.Second)
	if !ok || rec.Status != RunCancelled || rec.WorkspaceID != "ws_1" {
		t.Fatalf("CachedRecord = (%+v, %v), want CANCELLED/ws_1", rec, ok)
	}
}
