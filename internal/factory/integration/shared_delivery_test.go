package integration

import (
	"context"
	"testing"

	"github.com/aegis/aegis/internal/factory/workitem"
)

func TestEveryFactoryOfADeliveryAnswers(t *testing.T) {
	ctx := context.Background()
	deliveries, replies := NewMemoryDeliveryStore(), NewMemoryReplyStore()
	payload := []byte(`{"action":"opened","repository":{"full_name":"acme/app"},"issue":{"number":5}}`)
	if _, _, err := deliveries.InsertIdempotent(ctx, Delivery{
		ID: "dlv_1", Source: "github", DeliveryID: "gh-1", WorkspaceID: "ws_1", FactoryID: "fac_1",
		WorkItemIDs: []string{"wi_1", "wi_2"}, SignatureOK: true, PayloadSHA256: PayloadSHA256(payload), Payload: payload,
	}); err != nil {
		t.Fatal(err)
	}
	var asked []string
	sink := &Sink{
		Fanout:     &ReplyFanout{Store: replies, Registry: NewRegistry(&OutboundHTTP{Transport: &fakeOutboundTransport{}}, nil)},
		Deliveries: deliveries,
		RepoAllowed: func(_ context.Context, _, factoryID, _, _ string) bool {
			asked = append(asked, factoryID)
			return true
		},
	}
	send := func(wi, factory string) {
		_ = sink.Send(ctx, workitem.Reply{WorkItemID: wi, Kind: ReplyAck, Body: "hello", SourceRef: map[string]any{"delivery_id": "dlv_1"},
			Refs: map[string]any{"event_seq": int64(1), "workspace_id": "ws_1", "factory_id": factory}})
	}
	send("wi_1", "fac_1")
	send("wi_2", "fac_2")
	send("wi_forged", "fac_3") // the delivery did not start it
	if got := replies.Snapshot(); len(got) != 2 || got[1].WorkItemID != "wi_2" {
		t.Fatalf("replies: %+v", got)
	}
	if len(asked) != 2 || asked[1] != "fac_2" {
		t.Fatalf("the repository was checked for %v", asked)
	}
}
