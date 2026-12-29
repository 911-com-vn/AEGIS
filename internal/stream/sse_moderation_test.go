package stream

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/redact"
)

func collectSSEDeltas(t *testing.T, body string) (combined string, events []string) {
	t.Helper()
	var b strings.Builder
	var curEvent string
	for _, line := range strings.Split(body, "\n") {
		if strings.HasPrefix(line, "event: ") {
			curEvent = strings.TrimPrefix(line, "event: ")
			events = append(events, curEvent)
		} else if strings.HasPrefix(line, "data: ") && (curEvent == "run.output.delta" || curEvent == "output") {
			var obj map[string]any
			if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &obj); err == nil {
				if d, ok := obj["delta"].(string); ok {
					if rep, _ := obj["replace"].(bool); rep {
						b.Reset()
					}
					b.WriteString(d)
				}
			}
		}
	}
	return b.String(), events
}

func TestServeSSEModeratesSplitShortSecret(t *testing.T) {
	t.Setenv("AEGIS_STREAM_MODERATION", "1")
	hub := NewHub()
	h := NewHandler(hub)
	h.Heartbeat = 0
	h.DrainTimeout = 100 * time.Millisecond

	rec := httptest.NewRecorder()
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	req := httptest.NewRequest(http.MethodGet, "/sse", nil).WithContext(ctx)

	hub.Publish(Event{RunID: "r-split", Seq: 1, Type: "run.output.delta", Data: []byte(`{"delta":"hello sk-proj-123456"}`)})
	hub.Publish(Event{RunID: "r-split", Seq: 2, Type: "run.output.delta", Data: []byte(`{"delta":"7890abcdefghijklmnop done"}`)})
	hub.Publish(Event{RunID: "r-split", Seq: 3, Type: "run.completed", End: true, Data: []byte(`{"status":"ok"}`)})

	_ = h.ServeSSE(rec, req, "r-split", "")
	body := rec.Body.String()
	if strings.Contains(body, "sk-proj-123456") || strings.Contains(body, "7890abcdefghijklmnop") {
		t.Fatalf("raw split secret leaked through ServeSSE:\n%s", body)
	}
	combined, events := collectSSEDeltas(t, body)
	if !strings.Contains(combined, "hello ") || !strings.Contains(combined, " done") {
		t.Fatalf("expected safe surrounding text preserved, got %q (body=%s)", combined, body)
	}
	// Delta flush must arrive before run.completed.
	lastDelta, doneIdx := -1, -1
	for i, ev := range events {
		if ev == "run.output.delta" {
			lastDelta = i
		}
		if ev == "run.completed" && doneIdx == -1 {
			doneIdx = i
		}
	}
	if lastDelta == -1 || doneIdx == -1 || lastDelta > doneIdx {
		t.Fatalf("expected moderated delta flushed before run.completed, events=%v", events)
	}
}

func TestServeSSEModeratesMultiSegmentWithoutDuplication(t *testing.T) {
	hub := NewHub()
	h := NewHandler(hub)
	h.Heartbeat = 0
	h.DrainTimeout = 100 * time.Millisecond
	h.ModeratorFactory = func() *redact.StreamModerator {
		return redact.NewStreamModerator(64, nil)
	}

	rec := httptest.NewRecorder()
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	req := httptest.NewRequest(http.MethodGet, "/sse", nil).WithContext(ctx)

	marker := "UNIQUE_CLEAN_PREFIX_"
	seg1 := marker + strings.Repeat("a", 60)
	seg2 := strings.Repeat("b", 40) + " sk-proj-1234567890abcdefghijklmnop end"
	hub.Publish(Event{RunID: "r-multi", Seq: 1, Type: "run.output.delta", Data: []byte(fmt.Sprintf(`{"delta":%q}`, seg1))})
	hub.Publish(Event{RunID: "r-multi", Seq: 2, Type: "run.output.delta", Data: []byte(fmt.Sprintf(`{"delta":%q}`, seg2))})
	hub.Publish(Event{RunID: "r-multi", Seq: 3, Type: "run.completed", End: true, Data: []byte(`{"status":"ok"}`)})

	_ = h.ServeSSE(rec, req, "r-multi", "")
	body := rec.Body.String()
	if strings.Contains(body, "sk-proj-1234567890abcdefghijklmnop") {
		t.Fatalf("secret leaked in multi-segment stream:\n%s", body)
	}
	combined, _ := collectSSEDeltas(t, body)
	if cnt := strings.Count(combined, marker); cnt != 1 {
		t.Fatalf("expected prefix exactly once, got %d in %q", cnt, combined)
	}
	if !strings.HasSuffix(combined, " end") {
		t.Fatalf("expected trailing text preserved, got %q", combined)
	}
}

func TestServeSSEModeratorErrorFailsClosed(t *testing.T) {
	hub := NewHub()
	h := NewHandler(hub)
	h.Heartbeat = 0
	h.DrainTimeout = 100 * time.Millisecond
	h.ModeratorFactory = func() *redact.StreamModerator {
		return redact.NewStreamModerator(8, func(string) (redact.ModerationResult, error) {
			return redact.ModerationResult{}, errors.New("evaluator unavailable")
		})
	}

	rec := httptest.NewRecorder()
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	req := httptest.NewRequest(http.MethodGet, "/sse", nil).WithContext(ctx)

	hub.Publish(Event{RunID: "r-err", Seq: 1, Type: "run.output.delta", Data: []byte(`{"delta":"TOP_SECRET_12345"}`)})
	hub.Publish(Event{RunID: "r-err", Seq: 2, Type: "run.output.delta", Data: []byte(`{"delta":"FOLLOWUP_SECRET"}`)})

	_ = h.ServeSSE(rec, req, "r-err", "")
	body := rec.Body.String()
	if strings.Contains(body, "TOP_SECRET_12345") || strings.Contains(body, "FOLLOWUP_SECRET") {
		t.Fatalf("unmoderated text leaked on evaluator error:\n%s", body)
	}
}

func TestServeSSEModeratorDirectOutputReplaces(t *testing.T) {
	hub := NewHub()
	h := NewHandler(hub)
	h.Heartbeat = 0
	h.DrainTimeout = 100 * time.Millisecond
	h.ModeratorFactory = func() *redact.StreamModerator {
		return redact.NewStreamModerator(8, func(seg string) (redact.ModerationResult, error) {
			if strings.Contains(seg, "BAD") {
				return redact.ModerationResult{
					Flagged:        true,
					Action:         redact.ModerationActionDirectOutput,
					PresetResponse: "[BLOCKED]",
				}, nil
			}
			return redact.ModerationResult{Action: redact.ModerationActionAllow}, nil
		})
	}

	rec := httptest.NewRecorder()
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	req := httptest.NewRequest(http.MethodGet, "/sse", nil).WithContext(ctx)

	hub.Publish(Event{RunID: "r-dir", Seq: 1, Type: "run.output.delta", Data: []byte(`{"delta":"ok text "}`)})
	hub.Publish(Event{RunID: "r-dir", Seq: 2, Type: "run.output.delta", Data: []byte(`{"delta":"BAD STUFF"}`)})
	hub.Publish(Event{RunID: "r-dir", Seq: 3, Type: "run.output.delta", Data: []byte(`{"delta":"AFTER_BLOCK"}`)})

	_ = h.ServeSSE(rec, req, "r-dir", "")
	body := rec.Body.String()
	if strings.Contains(body, "BAD STUFF") || strings.Contains(body, "AFTER_BLOCK") {
		t.Fatalf("blocked content leaked in DirectOutput mode:\n%s", body)
	}
	combined, _ := collectSSEDeltas(t, body)
	if combined != "[BLOCKED]" {
		t.Fatalf("expected replaced output [BLOCKED], got %q (body=%s)", combined, body)
	}
}
