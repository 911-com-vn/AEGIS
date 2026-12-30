package stream

import (
	"testing"
)

func TestUnsavedQueueFIFOAndZeroing(t *testing.T) {
	var q unsavedQueue
	for i := 1; i <= maxUnsaved; i++ {
		if q.pushBack(unsaved{ev: Event{Seq: i, Data: []byte("payload")}, floor: i}) {
			t.Fatalf("unexpected drop at i=%d", i)
		}
	}
	// Overflow drops oldest (Seq=1) and appends maxUnsaved+1.
	if !q.pushBack(unsaved{ev: Event{Seq: maxUnsaved + 1, Data: []byte("overflow")}, floor: maxUnsaved + 1}) {
		t.Fatal("expected drop on overflow")
	}
	// Pop front should return Seq=2 and zero its backing slot so Data is GC-eligible.
	got, ok := q.popFront()
	if !ok || got.ev.Seq != 2 {
		t.Fatalf("expected Seq=2, got %+v (ok=%v)", got, ok)
	}
	prevIdx := (q.head - 1 + len(q.buf)) % len(q.buf)
	if q.buf[prevIdx].ev.Data != nil {
		t.Fatal("expected popped slot Data to be zeroed for GC")
	}
	// Push front restores Seq=2 at the front with zero allocations.
	if dropped := q.pushFront(got); dropped {
		t.Fatal("unexpected drop when pushing front into non-full queue")
	}
	got2, ok := q.popFront()
	if !ok || got2.ev.Seq != 2 {
		t.Fatalf("expected restored Seq=2, got %+v (ok=%v)", got2, ok)
	}
	// Push front when full drops oldest queued element and reports dropped=true.
	if dropped := q.pushBack(unsaved{ev: Event{Seq: 99999}}); dropped {
		t.Fatal("unexpected drop refilling one slot")
	}
	if !q.pushFront(unsaved{ev: Event{Seq: 2}}) {
		t.Fatal("expected pushFront on full queue to report dropped=true")
	}
	q.reset()
	if q.buf != nil || q.n != 0 || q.head != 0 {
		t.Fatalf("expected reset queue, got n=%d head=%d bufNil=%v", q.n, q.head, q.buf == nil)
	}
}

func BenchmarkUnsavedQueueRetry(b *testing.B) {
	b.Run("slice_prepend_before", func(b *testing.B) {
		s := make([]unsaved, maxUnsaved)
		for i := range s {
			s[i] = unsaved{ev: Event{Seq: i}}
		}
		b.ResetTimer()
		for range b.N {
			next := s[0]
			s = s[1:]
			s = append([]unsaved{next}, s...)
		}
	})

	b.Run("ring_pushFront_after", func(b *testing.B) {
		var q unsavedQueue
		for i := range maxUnsaved {
			q.pushBack(unsaved{ev: Event{Seq: i}})
		}
		b.ResetTimer()
		for range b.N {
			next, _ := q.popFront()
			q.pushFront(next)
		}
	})
}
