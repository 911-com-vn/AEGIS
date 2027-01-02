package metrics

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestBuildRunSpanTreeAndOTLPPayload(t *testing.T) {
	now := time.Date(2027, 1, 2, 12, 0, 0, 0, time.UTC)
	spans := BuildRunSpanTree(RunTraceInput{
		RunID:         "run_test_01",
		WorkspaceID:   "ws_default",
		NodeID:        "node_macos_macbook_01",
		Engine:        "claude",
		Model:         "MiniMax-M4[1m]",
		Lane:          "slow",
		Status:        "DONE",
		PromptPreview: "Add unit tests",
		StartedAt:     now.Add(-15 * time.Second),
		EndedAt:       now,
		DurationMs:    15000,
		CostUSD:       0.42,
		InputTokens:   5000,
		OutputTokens:  800,
		CacheReadToks: 4200,
	})
	if len(spans) != 2 {
		t.Fatalf("got %d spans, want 2", len(spans))
	}
	if spans[0].Kind != SpanKindAgent || spans[1].Kind != SpanKindLLM {
		t.Fatalf("unexpected span kinds: %s, %s", spans[0].Kind, spans[1].Kind)
	}
	if spans[1].ParentSpanID != spans[0].SpanID {
		t.Fatalf("child parentSpanId=%q want %q", spans[1].ParentSpanID, spans[0].SpanID)
	}

	raw, err := BuildOTLPPayload("aegis-gateway", spans)
	if err != nil {
		t.Fatalf("BuildOTLPPayload: %v", err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("unmarshal payload: %v", err)
	}
	rs := decoded["resourceSpans"].([]any)
	if len(rs) != 1 {
		t.Fatalf("expected 1 resourceSpan, got %d", len(rs))
	}
}

func TestOTLPExporterDeliveryStatuses(t *testing.T) {
	var gotAuth, gotCT, gotBody string
	statusToReturn := http.StatusOK
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		gotAuth = r.Header.Get("Authorization")
		gotCT = r.Header.Get("Content-Type")
		gotBody = string(b)
		w.WriteHeader(statusToReturn)
	}))
	defer srv.Close()

	spans := BuildRunSpanTree(RunTraceInput{RunID: "run_otlp_1", Engine: "claude", Status: "DONE", EndedAt: time.Now().UTC()})
	exp := NewOTLPExporter(OTLPConfig{
		Endpoint:    srv.URL + "/v1/traces",
		AuthHeader:  "Bearer phoenix-key",
		ServiceName: "aegis-gateway",
		Timeout:     2 * time.Second,
	}, srv.Client())

	st, err := exp.ExportSpans(context.Background(), spans)
	if err != nil || st != DeliveryAcked {
		t.Fatalf("got status=%q err=%v, want acked", st, err)
	}
	if gotAuth != "Bearer phoenix-key" || gotCT != "application/x-protobuf" || len(gotBody) == 0 {
		t.Fatalf("unexpected auth=%q ct=%q bodyLen=%d", gotAuth, gotCT, len(gotBody))
	}

	statusToReturn = http.StatusBadGateway
	st, err = exp.ExportSpans(context.Background(), spans)
	if err == nil || st != DeliveryFailed {
		t.Fatalf("got status=%q err=%v, want failed", st, err)
	}
}
