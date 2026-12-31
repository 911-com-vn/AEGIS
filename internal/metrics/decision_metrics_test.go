package metrics

import (
	"testing"
	"time"
)

func TestRecordDecisionExportsPrometheusSeries(t *testing.T) {
	reg := NewRegistry()
	reg.RecordDecision("foreman_route", "ok", 145*time.Millisecond, 3200)
	reg.RecordDecision("injection_guard", "sovereign", 0, 0)

	mfs, err := reg.Reg.Gather()
	if err != nil {
		t.Fatalf("Gather failed: %v", err)
	}
	found := map[string]bool{}
	for _, mf := range mfs {
		found[mf.GetName()] = true
	}
	for _, want := range []string{
		"aegis_decision_requests_total",
		"aegis_decision_latency_seconds",
		"aegis_decision_input_tokens_total",
	} {
		if !found[want] {
			t.Fatalf("expected metric family %q in registry, got %v", want, found)
		}
	}
}
