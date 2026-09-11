package queue

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/cluster"
	"github.com/hibiken/asynq"
)

// fakePublisher records the dispatch it was asked to publish.
type fakePublisher struct {
	nodeID string
	task   DispatchTask
}

func (f *fakePublisher) PublishDispatch(_ context.Context, nodeID string, t DispatchTask) error {
	f.nodeID = nodeID
	f.task = t
	return nil
}

func TestDispatchHandlerPicksLeastLoaded(t *testing.T) {
	reg := cluster.NewRegistry()
	reg.Upsert(cluster.NodeStatus{NodeID: "node_a", Online: true, Active: true, ActiveLoad: 3, LastHeartbeat: time.Now()})
	reg.Upsert(cluster.NodeStatus{NodeID: "node_b", Online: true, Active: true, ActiveLoad: 0, LastHeartbeat: time.Now()})
	disp := cluster.NewDispatcher(reg)
	pub := &fakePublisher{}
	h := NewDispatchHandler(disp, pub)

	payload, _ := json.Marshal(DispatchTask{WorkspaceID: "ws_x", RunID: "run_1", Lane: "fast", Prompt: "p"})
	err := h.ProcessTask(context.Background(), asynq.NewTask(TypeName, payload))
	if err != nil {
		t.Fatalf("ProcessTask: %v", err)
	}
	if pub.nodeID != "node_b" {
		t.Fatalf("picked %q, want node_b (least loaded)", pub.nodeID)
	}
	if pub.task.RunID != "run_1" {
		t.Fatalf("task run_id = %q, want run_1", pub.task.RunID)
	}
}

func TestDispatchHandlerNoNodes(t *testing.T) {
	reg := cluster.NewRegistry()
	disp := cluster.NewDispatcher(reg)
	pub := &fakePublisher{}
	h := NewDispatchHandler(disp, pub)

	payload, _ := json.Marshal(DispatchTask{WorkspaceID: "ws_x", RunID: "run_1"})
	err := h.ProcessTask(context.Background(), asynq.NewTask(TypeName, payload))
	if err == nil {
		t.Fatal("expected error when no nodes available")
	}
}
