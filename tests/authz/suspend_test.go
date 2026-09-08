// T6 — human suspend → all affected agent runs SIGINT within 5s.
package authz_test

import (
	"context"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/agentctl"
)

func TestHumanSuspendFansOutWithinFiveSeconds(t *testing.T) {
	d := agentctl.NewDispatcher(nil)
	for _, id := range []string{"r1", "r2", "r3"} {
		d.Register(id)
	}
	done := make(chan struct{})
	start := time.Now()
	go func() {
		d.SuspendAll(context.Background(), nil)
		close(done)
	}()
	select {
	case <-done:
		if elapsed := time.Since(start); elapsed > 5*time.Second {
			t.Errorf("T6: %v > 5s", elapsed)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("T6 timeout")
	}
}

func TestHumanSuspendWithCancelCallbackWithinFiveSeconds(t *testing.T) {
	cancelled := make(chan string, 10)
	d := agentctl.NewDispatcher(func(_ context.Context, runID string) {
		cancelled <- runID
	})
	for _, id := range []string{"r1", "r2", "r3"} {
		d.Register(id)
	}
	start := time.Now()
	d.SuspendAll(context.Background(), nil)
	elapsed := time.Since(start)
	close(cancelled)
	if elapsed > 5*time.Second {
		t.Errorf("T6 with cancel: %v > 5s", elapsed)
	}
	count := 0
	for range cancelled {
		count++
	}
	if count != 3 {
		t.Errorf("callback invocations: got %d want 3", count)
	}
}
