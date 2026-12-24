package automation

import "testing"

func TestWebhookHistoryAskerAndAntiLoop(t *testing.T) {
	h := NewWebhookCallHistory(2)
	h.Record(WebhookCallRecord{CallID: "c1", RuleID: "r1", Outcome: "accepted"})
	h.Record(WebhookCallRecord{CallID: "c2", RuleID: "r1", Outcome: "skipped", SkipReason: "filter"})
	h.Record(WebhookCallRecord{CallID: "c3", RuleID: "r2", Outcome: "accepted"})
	if got := h.List(""); len(got) != 2 || got[0].CallID != "c3" {
		t.Fatalf("unexpected history: %+v", got)
	}
	if ctx := FormatConnectorAskerContext(AskerContext{Channel: "slack", Place: "#eng", SenderName: "Alice"}); ctx == "" {
		t.Fatal("empty asker context")
	}
	if !IsSelfTriggeredEvent("bot_1", "BOT_1", nil, "") {
		t.Fatal("must block self-triggered event")
	}
	if !IsSelfTriggeredEvent("bot_1", "user", map[string]bool{"d1": true}, "d1") {
		t.Fatal("must block duplicate delivery")
	}
}
