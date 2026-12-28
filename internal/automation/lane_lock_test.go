package automation

import (
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
)

func TestLaneLockerSerializesAndEvictsIdleLanes(t *testing.T) {
	ll := NewLaneLocker()

	var active atomic.Int32
	var maxOverlap atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ll.InLane("aut_same", func() {
				cur := active.Add(1)
				for {
					prev := maxOverlap.Load()
					if cur <= prev || maxOverlap.CompareAndSwap(prev, cur) {
						break
					}
				}
				active.Add(-1)
			})
		}()
	}
	wg.Wait()
	if got := maxOverlap.Load(); got != 1 {
		t.Fatalf("expected strict serialization (maxOverlap=1), got %d", got)
	}
	if got := ll.ActiveLanes(); got != 0 {
		t.Fatalf("expected 0 retained lanes after idle, got %d", got)
	}

	// Ensure ephemeral automation IDs do not accumulate in memory.
	for i := 0; i < 5000; i++ {
		ll.InLane(fmt.Sprintf("aut_ephemeral_%d", i), func() {})
	}
	if got := ll.ActiveLanes(); got != 0 {
		t.Fatalf("expected 0 retained lanes after 5000 ephemeral runs, got %d", got)
	}
}

func BenchmarkLaneLockerEphemeral(b *testing.B) {
	ll := NewLaneLocker()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		ll.InLane("aut_bench", func() {})
	}
}
