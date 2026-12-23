package queue

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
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

func TestDispatchHandlerMatchesRunnerLabels(t *testing.T) {
	reg := cluster.NewRegistry()
	reg.Upsert(cluster.NodeStatus{NodeID: "node_a", Online: true, Active: true, ActiveLoad: 0, Labels: []string{"linux"}, LastHeartbeat: time.Now()})
	reg.Upsert(cluster.NodeStatus{NodeID: "node_b", Online: true, Active: true, ActiveLoad: 5, Labels: []string{"linux", "docker"}, LastHeartbeat: time.Now()})
	pub := &fakePublisher{}
	h := NewDispatchHandler(cluster.NewDispatcher(reg), pub)

	payload, _ := json.Marshal(DispatchTask{WorkspaceID: "ws_x", RunID: "run_lbl", RunnerLabels: []string{"docker"}})
	if err := h.ProcessTask(context.Background(), asynq.NewTask(TypeName, payload)); err != nil {
		t.Fatalf("ProcessTask: %v", err)
	}
	if pub.nodeID != "node_b" {
		t.Fatalf("picked %q, want node_b (only node with docker label)", pub.nodeID)
	}
}

func TestDispatchHandlerNoMatchingNode(t *testing.T) {
	reg := cluster.NewRegistry()
	reg.Upsert(cluster.NodeStatus{NodeID: "node_a", Online: true, Active: true, ActiveLoad: 0, Labels: []string{"linux"}, LastHeartbeat: time.Now()})
	pub := &fakePublisher{}
	h := NewDispatchHandler(cluster.NewDispatcher(reg), pub)

	payload, _ := json.Marshal(DispatchTask{WorkspaceID: "ws_x", RunID: "run_nomatch", RunnerLabels: []string{"linux", "docker"}})
	err := h.ProcessTask(context.Background(), asynq.NewTask(TypeName, payload))
	if err == nil || !errors.Is(err, cluster.ErrNoMatchingNode) {
		t.Fatalf("err = %v, want ErrNoMatchingNode", err)
	}
	if pub.nodeID != "" {
		t.Fatalf("must not dispatch to an unmatched node, got %q", pub.nodeID)
	}
}

func TestDispatchHandlerIsolationRequiresNodeLabel(t *testing.T) {
	reg := cluster.NewRegistry()
	reg.Upsert(cluster.NodeStatus{NodeID: "node_plain", Online: true, Active: true, ActiveLoad: 0, Labels: []string{"linux"}, LastHeartbeat: time.Now()})
	reg.Upsert(cluster.NodeStatus{NodeID: "node_gvisor", Online: true, Active: true, ActiveLoad: 4, Labels: []string{"linux", "isolation:gvisor"}, LastHeartbeat: time.Now()})

	pub := &fakePublisher{}
	h := NewDispatchHandler(cluster.NewDispatcher(reg), pub)
	payload, _ := json.Marshal(DispatchTask{WorkspaceID: "ws_x", RunID: "run_gv", Isolation: "gvisor"})
	if err := h.ProcessTask(context.Background(), asynq.NewTask(TypeName, payload)); err != nil {
		t.Fatalf("ProcessTask(gvisor): %v", err)
	}
	if pub.nodeID != "node_gvisor" {
		t.Fatalf("picked %q, want node_gvisor (never downgrade isolation)", pub.nodeID)
	}

	// microvm: no node advertises the runtime -> error, nothing published.
	pub2 := &fakePublisher{}
	h2 := NewDispatchHandler(cluster.NewDispatcher(reg), pub2)
	payload, _ = json.Marshal(DispatchTask{WorkspaceID: "ws_x", RunID: "run_mv", Isolation: "microvm"})
	err := h2.ProcessTask(context.Background(), asynq.NewTask(TypeName, payload))
	if err == nil || !errors.Is(err, cluster.ErrNoMatchingNode) {
		t.Fatalf("microvm err = %v, want ErrNoMatchingNode", err)
	}
	if pub2.nodeID != "" {
		t.Fatalf("microvm must not dispatch to %q", pub2.nodeID)
	}

	// Unknown isolation tier is rejected outright.
	pub3 := &fakePublisher{}
	h3 := NewDispatchHandler(cluster.NewDispatcher(reg), pub3)
	payload, _ = json.Marshal(DispatchTask{WorkspaceID: "ws_x", RunID: "run_unk", Isolation: "firecracker"})
	if err := h3.ProcessTask(context.Background(), asynq.NewTask(TypeName, payload)); err == nil {
		t.Fatal("unknown isolation: expected error")
	}
	if pub3.nodeID != "" {
		t.Fatalf("unknown isolation must not dispatch to %q", pub3.nodeID)
	}
}

func TestDispatchTaskJSONRoundTripF17Fields(t *testing.T) {
	in := DispatchTask{
		WorkspaceID: "ws_x", RunID: "run_f17", Profile: "readonly",
		Model: "claude-sonnet-4-6", ReasoningLevel: "high", Isolation: "gvisor",
		EgressBroker: true, WorkloadToken: "wt.jwt", RunnerLabels: []string{"linux", "docker"},
		WorkerInvocationID: "winv_01ABC",
	}
	raw, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	var out DispatchTask
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	if out.Profile != in.Profile || out.Model != in.Model || out.ReasoningLevel != in.ReasoningLevel ||
		out.Isolation != in.Isolation || out.EgressBroker != in.EgressBroker || out.WorkloadToken != in.WorkloadToken ||
		out.WorkerInvocationID != in.WorkerInvocationID || len(out.RunnerLabels) != 2 {
		t.Fatalf("roundtrip mismatch: %+v", out)
	}
	// F17 §8.1 contract field names the daemon reads.
	for _, key := range []string{
		"\"profile\"", "\"model\"", "\"reasoning_level\"", "\"isolation\"",
		"\"egress_broker\"", "\"workload_token\"", "\"runner_labels\"", "\"worker_invocation_id\"",
	} {
		if !strings.Contains(string(raw), key) {
			t.Fatalf("missing json key %s in %s", key, raw)
		}
	}
}
