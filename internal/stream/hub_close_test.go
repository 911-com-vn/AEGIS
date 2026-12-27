package stream

import (
	"testing"
	"time"
)

func TestHubScheduleCloseReleasesMemory(t *testing.T) {
	h := NewHub()
	h.Publish(Event{RunID: "run_1", Seq: 1, Type: "completed", Data: []byte(`{"status":"COMPLETED"}`)})
	if got := h.ActiveRuns(); got != 1 {
		t.Fatalf("ActiveRuns = %d, want 1", got)
	}

	sub, cancel := h.Subscribe("run_1", "", 4)
	defer cancel()

	// Receive replayed event before scheduled close fires.
	select {
	case ev := <-sub:
		if ev.Seq != 1 || ev.Type != "completed" {
			t.Fatalf("unexpected event: %+v", ev)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for replayed event")
	}

	h.ScheduleClose("run_1", 25*time.Millisecond)
	// Second schedule call is a no-op.
	h.ScheduleClose("run_1", time.Hour)

	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if h.ActiveRuns() == 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if got := h.ActiveRuns(); got != 0 {
		t.Fatalf("ActiveRuns after ScheduleClose = %d, want 0", got)
	}
	if retained := h.Retained("run_1"); len(retained) != 0 {
		t.Fatalf("Retained = %d, want 0", len(retained))
	}
	// Subscriber channel must be closed cleanly.
	select {
	case _, ok := <-sub:
		if ok {
			t.Fatal("expected subscriber channel to be closed")
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for subscriber channel close")
	}
}

func TestHubScheduleCloseImmediate(t *testing.T) {
	h := NewHub()
	h.Publish(Event{RunID: "run_now", Seq: 1, Type: "failed"})
	h.ScheduleClose("run_now", 0)
	if got := h.ActiveRuns(); got != 0 {
		t.Fatalf("ActiveRuns = %d, want 0", got)
	}
}
