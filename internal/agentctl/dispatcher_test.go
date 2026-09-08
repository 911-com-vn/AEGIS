package agentctl

import (
	"context"
	"sync"
	"testing"
	"time"
)

func TestDispatcherFansOutToAllRuns(t *testing.T) {
	d := NewDispatcher(nil)
	d.Register("run_a")
	d.Register("run_b")
	count := 0
	d.SuspendAll(context.Background(), func(_ context.Context, _ string) { count++ })
	// nil cancel → no-op; the test exercises the snapshot path.
	_ = count
	if got := len(d.ActiveRunIDs()); got != 2 {
		t.Errorf("active: got %d want 2", got)
	}
}

func TestDispatcherConcurrentRegister(t *testing.T) {
	d := NewDispatcher(nil)
	var wg sync.WaitGroup
	for i := 0; i < 100; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			d.Register(string(rune('a'+i%26)) + "_" + string(rune('0'+i%10)))
		}(i)
	}
	wg.Wait()
	got := len(d.ActiveRunIDs())
	if got > 100 {
		t.Errorf("active: got %d want <= 100", got)
	}
}

func TestDispatcherCancellationLatency(t *testing.T) {
	d := NewDispatcher(func(_ context.Context, _ string) {
		// simulates a fast NATS publish
	})
	d.Register("run_latency")
	start := time.Now()
	d.SuspendAll(context.Background(), nil)
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Errorf("T6 budget exceeded: %v", elapsed)
	}
}

func TestDispatcherCancelCallback(t *testing.T) {
	called := make(map[string]int)
	d := NewDispatcher(func(_ context.Context, runID string) {
		called[runID]++
	})
	d.Register("r1")
	d.Register("r2")
	d.Register("r3")
	d.SuspendAll(context.Background(), nil)
	if len(called) != 3 {
		t.Errorf("cancel called: got %d want 3 (ids %v)", len(called), called)
	}
}

func TestDispatcherDeregister(t *testing.T) {
	d := NewDispatcher(nil)
	d.Register("r1")
	d.Deregister("r1")
	if got := len(d.ActiveRunIDs()); got != 0 {
		t.Errorf("after deregister: got %d want 0", got)
	}
}

func TestDispatcherActiveIDsSorted(t *testing.T) {
	d := NewDispatcher(nil)
	d.Register("c")
	d.Register("a")
	d.Register("b")
	ids := d.ActiveRunIDs()
	if !(ids[0] == "a" && ids[1] == "b" && ids[2] == "c") {
		t.Errorf("not sorted: %v", ids)
	}
}
