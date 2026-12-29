package metrics

import (
	"errors"
	"testing"
	"time"
)

func TestCanonicalTraceDerivedIDsAndUncertainState(t *testing.T) {
	t1 := TraceIDFor("run_abc")
	t2 := TraceIDFor("run_abc")
	if t1 != t2 || len(t1) != 32 {
		t.Fatalf("expected deterministic 32-hex trace ID, got %q / %q", t1, t2)
	}
	s1 := SpanIDFor(t1, "stage_1")
	if len(s1) != 16 || s1 == SpanIDFor(t1, "stage_2") {
		t.Fatalf("unexpected span ID: %q", s1)
	}
	now := time.Unix(2000, 0)
	if got := MarkStaleExporting(DeliveryExporting, now.Add(-time.Second), now); got != DeliveryUncertain {
		t.Fatalf("expected stale exporting -> uncertain, got %s", got)
	}
	if err := CanRetryDelivery(DeliveryUncertain, false); !errors.Is(err, ErrUncertainRequiresAck) {
		t.Fatalf("expected ErrUncertainRequiresAck, got %v", err)
	}
	if err := CanRetryDelivery(DeliveryUncertain, true); err != nil {
		t.Fatalf("expected acked retry allowed, got %v", err)
	}
}
