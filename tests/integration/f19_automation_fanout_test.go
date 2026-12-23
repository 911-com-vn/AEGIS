// tests/integration/f19_automation_fanout_test.go — enforces R26 (D19.2).
//
// One event matching N enabled automations creates N independent work items,
// each with its own run and idempotency key. No first-match, no cross-automation
// dedupe. Bot senders are skipped by default (skip_bots=all).
package integration

import (
	"context"
	"net/http"
	"testing"

	"github.com/aegis/aegis/internal/factory/integration"
)

func TestF19OneEventFansOutToEveryMatchingAutomation(t *testing.T) {
	h := f19NewHarness(t)
	filter := map[string]any{
		"repos":  []any{"acme/demo"},
		"labels": map[string]any{"in": []any{"factory-ready"}},
	}
	a1 := f19WireAutomation(h, "aut_f19_aaa", "github", "issue_labeled", filter)
	a2 := f19WireAutomation(h, "aut_f19_bbb", "github", "issue_labeled", filter)
	// A third automation in a different repo must not match.
	f19WireAutomation(h, "aut_f19_ccc", "github", "issue_labeled", map[string]any{
		"repos": []any{"other/repo"},
	})

	body := []byte(`{"action":"labeled","repository":{"full_name":"acme/demo"},
		"label":{"name":"factory-ready"},
		"issue":{"number":42,"title":"Ship F19","labels":[{"name":"factory-ready"}]},
		"sender":{"login":"alice","type":"User"}}`)
	status, raw := f19Do(t, h.app, http.MethodPost, "/api/v1/webhooks/github", body, f19GithubHeaders(body, "dlv-fanout-1"))
	if status != 202 {
		t.Fatalf("ingress: status=%d body=%s", status, raw)
	}
	processed := f19ProcessEnqueued(t, h)
	if len(processed) != 1 {
		t.Fatalf("processed=%d", len(processed))
	}
	d := processed[0]
	if d.ProcessStatus != integration.StatusDone {
		t.Fatalf("delivery status=%s error=%s", d.ProcessStatus, d.Error)
	}
	if len(d.MatchedAutomationIDs) != 2 || len(d.WorkItemIDs) != 2 {
		t.Fatalf("fan-out mismatch: matched=%v work_items=%v", d.MatchedAutomationIDs, d.WorkItemIDs)
	}
	if d.MatchedAutomationIDs[0] != a1.ID || d.MatchedAutomationIDs[1] != a2.ID {
		t.Fatalf("unstable match order: %v", d.MatchedAutomationIDs)
	}
	if d.WorkItemIDs[0] == d.WorkItemIDs[1] {
		t.Fatal("two automations produced the same work item")
	}
	// Each work item is a distinct F16 aggregate with its own run and key.
	for i, id := range d.WorkItemIDs {
		wi, err := h.wiSvc.Get(context.Background(), id)
		if err != nil {
			t.Fatalf("get %s: %v", id, err)
		}
		wantKey := "delivery:" + d.ID + ":" + d.MatchedAutomationIDs[i]
		if wi.IdempotencyKey != wantKey || wi.State != "queued" || wi.Source != "github" {
			t.Fatalf("work item %s: key=%s state=%s source=%s", id, wi.IdempotencyKey, wi.State, wi.Source)
		}
		if wi.SourceRef["automation_id"] != d.MatchedAutomationIDs[i] || wi.SourceRef["delivery_id"] != d.ID {
			t.Fatalf("missing attribution on %s: %+v", id, wi.SourceRef)
		}
	}
	// Re-running the worker is a no-op (delivery already processed).
	again, err := h.processor.Process(context.Background(), d.ID)
	if err != nil || len(again.WorkItemIDs) != 2 {
		t.Fatalf("re-process changed work items: %+v err=%v", again, err)
	}
	if got := len(h.wiStore.SnapshotF19()); got != 2 {
		t.Fatalf("work item count=%d, want 2", got)
	}
}

func TestF19BotSenderSkippedByDefault(t *testing.T) {
	h := f19NewHarness(t)
	f19WireAutomation(h, "aut_f19_bot", "github", "issue_labeled", map[string]any{
		"repos": []any{"acme/demo"},
	})
	body := []byte(`{"action":"labeled","repository":{"full_name":"acme/demo"},
		"label":{"name":"factory-ready"},"sender":{"login":"dependabot[bot]","type":"Bot"}}`)
	status, raw := f19Do(t, h.app, http.MethodPost, "/api/v1/webhooks/github", body, f19GithubHeaders(body, "dlv-bot-1"))
	if status != 202 {
		t.Fatalf("ingress: status=%d body=%s", status, raw)
	}
	processed := f19ProcessEnqueued(t, h)
	if processed[0].ProcessStatus != integration.StatusIgnored || len(processed[0].WorkItemIDs) != 0 {
		t.Fatalf("bot event must be ignored: %+v", processed[0])
	}
}
