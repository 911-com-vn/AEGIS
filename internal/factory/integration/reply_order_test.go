package integration

import (
	"context"
	"errors"
	"testing"
)

// flakyReplyAdapter fails the first send of one body.
type flakyReplyAdapter struct {
	Adapter
	failOnce string
	sent     []string
}

func (a *flakyReplyAdapter) Source() string { return "slack" }

func (a *flakyReplyAdapter) Reply(_ context.Context, _ ReplyTarget, m OutboundMessage) (string, error) {
	if m.Body == a.failOnce {
		a.failOnce = ""
		return "", errors.New("upstream 502")
	}
	a.sent = append(a.sent, m.Body)
	return "ref", nil
}

// A reply that has to be retried holds back the later ones of its work item,
// and only those.
func TestDispatchPendingKeepsOrderWithinAWorkItem(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryReplyStore()
	adapter := &flakyReplyAdapter{failOnce: "one"}
	registry := NewRegistry(nil, nil)
	registry.builtin["slack"] = adapter
	f := &ReplyFanout{Store: store, Registry: registry, Admission: NewAdmission(0, 0)}
	for i, r := range []struct{ item, body string }{{"wi_a", "one"}, {"wi_b", "other"}, {"wi_a", "two"}} {
		if _, _, err := f.Enqueue(ctx, ReplyRow{
			WorkItemID: r.item, Source: "slack", Kind: ReplyProgress, EventSeq: int64(i),
			Body: r.body, TargetRef: []byte(`{"source":"slack","channel":"c"}`),
		}); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 2; i++ {
		if _, err := f.DispatchPending(ctx, 10); err != nil {
			t.Fatal(err)
		}
	}
	want := []string{"other", "one", "two"}
	if len(adapter.sent) != len(want) {
		t.Fatalf("sent %v, want %v", adapter.sent, want)
	}
	for i := range want {
		if adapter.sent[i] != want[i] {
			t.Fatalf("sent %v, want %v", adapter.sent, want)
		}
	}
}
