package automation

import "testing"

func TestChannelHistoryScopeKey(t *testing.T) {
	a := ChannelHistoryScopeKey("WS1", "#eng", "t1")
	b := ChannelHistoryScopeKey("ws1", "#sales", "t1")
	if a == b || a != "ws1:#eng:t1" {
		t.Fatalf("unexpected scope keys: %q vs %q", a, b)
	}
}
