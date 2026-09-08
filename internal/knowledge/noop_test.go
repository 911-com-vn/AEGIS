package knowledge

import (
	"context"
	"testing"
)

func TestNoopRetrieveEmpty(t *testing.T) {
	var n Noop
	got, err := n.Retrieve(context.Background(), RetrieveQuery{Query: "anything"})
	if err != nil {
		t.Fatalf("Retrieve err %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("len=%d want 0", len(got))
	}
}

func TestNoopIngestNil(t *testing.T) {
	var n Noop
	if err := n.Ingest(context.Background(), Record{WorkspaceID: "ws_a", Vault: "wiki", Body: "hello"}); err != nil {
		t.Fatalf("Ingest err %v", err)
	}
}

func TestNoopHealthOK(t *testing.T) {
	var n Noop
	h := n.Health(context.Background())
	if !h.OK || h.LatencyP95Ms != 0 {
		t.Fatalf("Health=%+v", h)
	}
}

var _ Provider = (*Noop)(nil)
