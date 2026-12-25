package main

import (
	"strings"
	"testing"

	"github.com/aegis/aegis/internal/budget"
)

func TestLoopbackAPIBaseRefusesRemoteHosts(t *testing.T) {
	if got := loopbackAPIBase("http://127.0.0.1:9/"); got != "http://127.0.0.1:9" {
		t.Errorf("loopback = %q", got)
	}
	for _, raw := range []string{"", "https://api.example.com", "http://localhost.example.com", "http://10.0.0.1", "://"} {
		if got := loopbackAPIBase(raw); got != "" {
			t.Errorf("%q accepted as %q; the provider token would leave this machine", raw, got)
		}
	}
}

func TestReplyForNamesTheFailure(t *testing.T) {
	kind, body := replyFor(replyEvent{
		workItemID: "wi_1", typ: "work_item.transition",
		payload: map[string]any{"to_state": "blocked", "reason": "dispatch_failed"},
	})
	if kind != "error" || !strings.Contains(body, "blocked (dispatch_failed)") {
		t.Fatalf("kind=%s body=%q", kind, body)
	}
}

func TestSpendObserverCountsEachRunOnce(t *testing.T) {
	var got []float64
	o := &spendObserver{seen: map[string]bool{}, record: func(_ string, c float64) { got = append(got, c) }}
	o.Observe(budget.RunEvent{RunID: "run_1"})
	o.Observe(budget.RunEvent{RunID: "run_1", CostUSD: 0.5})
	o.Observe(budget.RunEvent{RunID: "run_1", CostUSD: 0.5}) // redelivery
	if len(got) != 1 || got[0] != 0.5 {
		t.Fatalf("recorded %v", got)
	}
}
