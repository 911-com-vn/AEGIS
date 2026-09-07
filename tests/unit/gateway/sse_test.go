package gateway

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/stream"
)

func TestSSEStreamBasic(t *testing.T) {
	hub := stream.NewHub()
	runID := "run_test"

	sub, cancel := hub.Subscribe(runID, "", 100) // from-beginning
	defer cancel()

	// Publish 3 events.
	for i := 1; i <= 3; i++ {
		hub.Publish(stream.Event{
			RunID: runID,
			Seq:   i,
			Type:  "test.event",
			Data:  []byte(fmt.Sprintf(`{"seq":%d}`, i)),
		})
	}

	// Read with timeout.
	ctx, cancelRead := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancelRead()
	got := drainEvents(t, ctx, sub)

	if len(got) != 3 {
		t.Fatalf("got %d events, want 3: %v", len(got), got)
	}
	for i, ev := range got {
		if ev.Seq != i+1 {
			t.Errorf("event %d: seq got %d want %d", i, ev.Seq, i+1)
		}
	}
}

func TestSSEResumeFromLastEventID(t *testing.T) {
	hub := stream.NewHub()
	runID := "run_resume"

	sub, cancel := hub.Subscribe(runID, "", 100)
	defer cancel()

	for i := 1; i <= 5; i++ {
		hub.Publish(stream.Event{
			RunID: runID,
			Seq:   i,
			Type:  "test",
			Data:  []byte(fmt.Sprintf(`{"seq":%d}`, i)),
		})
	}

	ctx, cancelRead := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancelRead()
	all := drainEvents(t, ctx, sub)
	if len(all) != 5 {
		t.Fatalf("got %d, want 5", len(all))
	}

	// Now subscribe with Last-Event-ID=3; should receive only events 4,5.
	sub2, cancel2 := hub.Subscribe(runID, "3", 100)
	defer cancel2()
	ctx2, cancelRead2 := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancelRead2()
	got := drainEvents(t, ctx2, sub2)

	if len(got) != 2 {
		t.Fatalf("resume: got %d events, want 2: %v", len(got), got)
	}
	if got[0].Seq != 4 || got[1].Seq != 5 {
		t.Errorf("resume seq: got %d,%d want 4,5", got[0].Seq, got[1].Seq)
	}
}

func TestSSEBackpressureCollapse(t *testing.T) {
	hub := stream.NewHub()
	runID := "run_bp"

	sub, cancel := hub.Subscribe(runID, "", 3) // tiny buffer
	defer cancel()

	// Publish 10 events without the subscriber draining.
	for i := 1; i <= 10; i++ {
		hub.Publish(stream.Event{
			RunID: runID,
			Seq:   i,
			Type:  "flood",
			Data:  []byte(fmt.Sprintf(`{"i":%d}`, i)),
		})
	}

	ctx, cancelRead := context.WithTimeout(context.Background(), 1*time.Second)
	defer cancelRead()
	got := drainEvents(t, ctx, sub)

	// With buffer=3 + collapse, we should get at least 1 collapse event.
	hasCollapse := false
	for _, ev := range got {
		if ev.Type == "run.output.collapsed" {
			hasCollapse = true
			break
		}
	}
	if !hasCollapse {
		t.Errorf("expected collapse event when buffer overflowed; got %d events", len(got))
	}
}

func TestSSEHandlerHTTP(t *testing.T) {
	hub := stream.NewHub()
	runID := "run_http"

	// Subscribe before publishing so the test does not race the event producer.
	sub, cancel := hub.Subscribe(runID, "", 100)
	hub.Publish(stream.Event{RunID: runID, Seq: 1, Type: "x", Data: []byte(`{"a":1}`)})
	select {
	case ev := <-sub:
		if ev.Seq != 1 {
			t.Fatalf("published event: seq got %d want 1", ev.Seq)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for published event")
	}
	cancel()

	// ServeSSE subscribes after the event was published and therefore receives
	// it from the hub's retained ring. A synthetic httptest request has no
	// disconnect signal, so use a short explicit drain timeout.
	handler := stream.NewHandlerWithTimeout(hub, 50*time.Millisecond)
	handler.Heartbeat = 0
	req := httptest.NewRequest(http.MethodGet, "/api/v1/runs/"+runID+"/events", nil)
	rec := httptest.NewRecorder()
	if err := handler.ServeSSE(rec, req, runID, ""); err != nil {
		t.Fatalf("ServeSSE: %v", err)
	}

	body := rec.Body.String()
	if !strings.Contains(body, "id: 1") {
		t.Errorf("SSE body: expected 'id: 1', got %q", body)
	}
}

// drainEvents reads from the subscriber until ctx expires or the channel closes.
func drainEvents(t *testing.T, ctx context.Context, sub <-chan stream.Event) []stream.Event {
	t.Helper()
	var out []stream.Event
	for {
		select {
		case <-ctx.Done():
			return out
		case ev, ok := <-sub:
			if !ok {
				return out
			}
			out = append(out, ev)
		}
	}
}

// keep bufio + bytes imported for downstream tests if added
var _ = bufio.NewReader
var _ = bytes.NewBuffer
