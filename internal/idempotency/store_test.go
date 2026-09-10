package idempotency

import (
	"sync"
	"testing"
	"time"
)

// Reserve must be a single atomic check-and-set: with N concurrent callers
// carrying the same key, exactly ONE wins. Put/Get as separate calls cannot
// give that guarantee, which is why the request handler used to dispatch
// duplicate runs (see internal/router/idempotency_race_test.go).
func TestReserveIsAtomicUnderConcurrency(t *testing.T) {
	const n = 128
	s := NewInMemoryStore(time.Minute)

	var (
		wg      sync.WaitGroup
		mu      sync.Mutex
		winners []string
		losers  = map[string]struct{}{}
	)
	start := make(chan struct{})
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			mine := "run_" + string(rune('a'+i%26)) + string(rune('0'+i/26))
			got, created := s.Reserve("ws_a", "same-key", mine)
			mu.Lock()
			defer mu.Unlock()
			if created {
				winners = append(winners, got)
			} else {
				losers[got] = struct{}{}
			}
		}(i)
	}
	close(start)
	wg.Wait()

	if len(winners) != 1 {
		t.Fatalf("Reserve: %d winners, want exactly 1 (%v)", len(winners), winners)
	}
	// Every loser must have been told the winner's run_id — that is what lets
	// the handler replay idempotently instead of dispatching again.
	if len(losers) != 1 {
		t.Fatalf("losers observed %d distinct run_ids, want 1 (%v)", len(losers), losers)
	}
	if _, ok := losers[winners[0]]; !ok {
		t.Fatalf("losers saw %v but the winner was %q", losers, winners[0])
	}
}

func TestReserveReturnsExistingThenLetsItExpire(t *testing.T) {
	s := NewInMemoryStore(30 * time.Millisecond)

	got, created := s.Reserve("ws_a", "k", "run_1")
	if !created || got != "run_1" {
		t.Fatalf("first Reserve = (%q,%v), want (run_1,true)", got, created)
	}
	got, created = s.Reserve("ws_a", "k", "run_2")
	if created || got != "run_1" {
		t.Fatalf("second Reserve = (%q,%v), want (run_1,false)", got, created)
	}

	time.Sleep(50 * time.Millisecond)
	got, created = s.Reserve("ws_a", "k", "run_3")
	if !created || got != "run_3" {
		t.Fatalf("after TTL Reserve = (%q,%v), want (run_3,true)", got, created)
	}
}

// Keys are scoped per workspace: the same key in another workspace is a
// different claim.
func TestReserveIsWorkspaceScoped(t *testing.T) {
	s := NewInMemoryStore(time.Minute)
	if _, created := s.Reserve("ws_a", "k", "run_a"); !created {
		t.Fatal("ws_a should win")
	}
	if _, created := s.Reserve("ws_b", "k", "run_b"); !created {
		t.Fatal("ws_b must not be blocked by ws_a's key")
	}
}
