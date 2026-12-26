package queue

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/cluster"
	"github.com/hibiken/asynq"
	"github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"
)

// confirmSetup returns a publisher and a node's connection. The run event
// stream is there, because it acknowledges dispatches too.
func confirmSetup(t *testing.T) (*NatsDispatchPublisher, *nats.Conn) {
	t.Helper()
	srv, err := server.NewServer(&server.Options{Host: "127.0.0.1", Port: -1, JetStream: true, StoreDir: t.TempDir(), NoLog: true, NoSigs: true})
	if err != nil {
		t.Fatal(err)
	}
	go srv.Start()
	t.Cleanup(srv.Shutdown)
	if !srv.ReadyForConnections(5 * time.Second) {
		t.Fatal("nats-server not ready")
	}
	node, err := nats.Connect(srv.ClientURL())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(node.Close)
	js, _ := node.JetStream()
	if _, err := js.AddStream(&nats.StreamConfig{Name: "AEGIS_RUN_EVENTS", Subjects: []string{"aegis.v1.*.run.>"}}); err != nil {
		t.Fatal(err)
	}
	pub, err := NewNatsDispatchPublisher(srv.ClientURL())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pub.Close)
	pub.Confirms = func(id string) bool { return id != "node_old" }
	pub.confirms.wait = 300 * time.Millisecond
	return pub, node
}

func ask(t *testing.T, node *nats.Conn, reply string) string {
	t.Helper()
	msg, err := node.Request(reply, []byte(`{"claim":true}`), 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	return string(msg.Data)
}

func TestDispatchIsConfirmedByTheNode(t *testing.T) {
	pub, node := confirmSetup(t)
	task := DispatchTask{WorkspaceID: "ws", RunID: "run_1"}

	// Nobody is listening, only the stream.
	stored, _ := node.SubscribeSync("aegis.v1.ws.run.*.*.dispatch")
	_ = node.Flush()
	if err := pub.PublishDispatch(t.Context(), "node_a", task); !errors.Is(err, ErrNodeUnreachable) {
		t.Fatalf("err = %v, want ErrNodeUnreachable", err)
	}
	// The node sees it only now: the run may be elsewhere.
	late, err := stored.NextMsg(time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if got := ask(t, node, late.Reply); got != "no" {
		t.Fatalf("late node was told %q", got)
	}

	replies := make(chan string, 1)
	sub, _ := node.Subscribe("aegis.v1.ws.run.node_b.run_1.dispatch", func(m *nats.Msg) {
		_ = node.PublishRequest(m.Reply, "nobody.hears.this", []byte(`{"claim":true}`))
		replies <- m.Reply
	})
	_ = node.Flush()
	if err := pub.PublishDispatch(t.Context(), "node_b", task); err != nil {
		t.Fatal(err)
	}
	if got := ask(t, node, <-replies); got != "go" {
		t.Fatalf("a node that lost the answer was told %q", got)
	}
	_ = sub.Unsubscribe()

	_, _ = node.Subscribe("aegis.v1.ws.run.node_c.run_1.dispatch", func(m *nats.Msg) { _ = m.Respond([]byte(`{"refuse":"standby"}`)) })
	_ = node.Flush()
	start := time.Now()
	if err := pub.PublishDispatch(t.Context(), "node_c", task); !errors.Is(err, ErrNodeUnreachable) || time.Since(start) > pub.confirms.wait {
		t.Fatalf("refusal: %v after %s", err, time.Since(start))
	}

	if err := pub.PublishDispatch(t.Context(), "node_old", task); err != nil {
		t.Fatalf("a node that does not confirm: %v", err)
	}
}

// deafNodes takes runs only on nodes that are not listed.
type deafNodes struct {
	deaf  map[string]bool
	asked []string
}

func (p *deafNodes) PublishDispatch(_ context.Context, node string, _ DispatchTask) error {
	p.asked = append(p.asked, node)
	if p.deaf[node] {
		return ErrNodeUnreachable
	}
	return nil
}

func TestRunMovesOnFromASilentNode(t *testing.T) {
	reg := cluster.NewRegistry()
	for i, id := range []string{"node_a", "node_b"} {
		reg.Upsert(cluster.NodeStatus{NodeID: id, Online: true, Active: true, ActiveLoad: i})
	}
	pub := &deafNodes{deaf: map[string]bool{"node_a": true}}
	h := NewDispatchHandler(cluster.NewDispatcher(reg), pub)
	process := func() error {
		payload, _ := json.Marshal(DispatchTask{WorkspaceID: "ws", RunID: "run_1"})
		return h.ProcessTask(t.Context(), asynq.NewTask(TypeName, payload))
	}
	for range 2 {
		if err := process(); err != nil {
			t.Fatal(err)
		}
	}
	// The second run does not wait for the silent node again.
	if got := fmt.Sprint(pub.asked); got != "[node_a node_b node_b]" {
		t.Fatalf("asked %s", got)
	}

	asked := time.Now().Add(-2 * probeEvery)
	h.silent["node_a"] = asked
	pub.deaf["node_b"], pub.asked = true, nil
	if err := process(); err == nil || CountsAsFailure(err) {
		t.Fatalf("err = %v, want one that keeps the run queued", err)
	}
	if len(pub.asked) != 2 {
		t.Fatalf("asked %v, want each node once", pub.asked)
	}
	// Right after that, a run fails without holding a worker.
	if err := process(); err == nil || len(pub.asked) != 2 {
		t.Fatalf("err = %v, asked %v", err, pub.asked)
	}
	h.silent["node_a"], pub.deaf = asked, nil
	if err := process(); err != nil {
		t.Fatalf("silent nodes are the last resort, not excluded: %v", err)
	}
}

func TestWaitingForANodeUsesNoRetry(t *testing.T) {
	reg := cluster.NewRegistry()
	h := NewDispatchHandler(cluster.NewDispatcher(reg), &deafNodes{})
	process := func(labels ...string) error {
		payload, _ := json.Marshal(DispatchTask{WorkspaceID: "ws", RunID: "run_1", RunnerLabels: labels})
		return h.ProcessTask(t.Context(), asynq.NewTask(TypeName, payload))
	}
	if err := process(); err == nil || CountsAsFailure(err) {
		t.Fatalf("no nodes: %v", err)
	}
	reg.Upsert(cluster.NodeStatus{NodeID: "node_a", Online: true, Active: true})
	reg.Upsert(cluster.NodeStatus{NodeID: "node_gpu", Labels: []string{"gpu"}})
	if err := process("gpu"); err == nil || CountsAsFailure(err) {
		t.Fatalf("the matching node is offline: %v", err)
	}
	if err := process("tpu"); err == nil || CountsAsFailure(err) {
		t.Fatalf("the node may not be back since the gateway started: %v", err)
	}
	h.started = time.Now().Add(-2 * reconnectGrace)
	if err := process("tpu"); !CountsAsFailure(err) {
		t.Fatalf("no such node: %v", err)
	}
	if CountsAsFailure(nil) {
		t.Fatal("success counted as failure")
	}
}

func TestWaitingForANodeEnds(t *testing.T) {
	var gaveUp []string
	h := NewDispatchHandler(cluster.NewDispatcher(cluster.NewRegistry()), &deafNodes{}).
		WithGiveUp(func(_ context.Context, task DispatchTask, _ error) { gaveUp = append(gaveUp, task.RunID) })
	stage := map[string]any{"work_item_id": "wi_1"}
	for _, tc := range []struct {
		task DispatchTask
		wait time.Duration
		ends bool
	}{
		{DispatchTask{RunID: "run"}, 50 * time.Minute, false},
		{DispatchTask{RunID: "run"}, 61 * time.Minute, true},
		{DispatchTask{RunID: "stage", Context: stage}, 14 * time.Minute, false},
		{DispatchTask{RunID: "stage", Context: stage}, 16 * time.Minute, true},
		{DispatchTask{RunID: "brokered", Context: stage, WorkloadToken: "t"}, 6 * time.Minute, true},
	} {
		gaveUp = nil
		tc.task.EnqueuedAt = time.Now().Add(-tc.wait)
		payload, _ := json.Marshal(tc.task)
		err := h.ProcessTask(t.Context(), asynq.NewTask(TypeName, payload))
		if errors.Is(err, asynq.SkipRetry) != tc.ends || (len(gaveUp) == 1) != tc.ends {
			t.Errorf("%s after %s: %v, gave up on %v", tc.task.RunID, tc.wait, err, gaveUp)
		}
	}
}
