package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/aegis/aegis/cmd/gateway"
	"github.com/aegis/aegis/internal/cluster"
	"github.com/aegis/aegis/internal/stream"
	"github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
)

// errNatsNotReady is returned when the embedded NATS server doesn't accept
// connections within the startup timeout.
var errNatsNotReady = errors.New("nats server not ready")

func TestNatsConsumerFanout(t *testing.T) {
	// Use embedded NATS server for test (github.com/nats-io/nats-server).
	// If unavailable, skip.
	ns, stop := startEmbeddedNats(t)
	defer stop()

	hub := stream.NewHub()
	runID := "run_nats_test"
	sub, cancel := hub.Subscribe(runID, "", 100)
	defer cancel()

	// Create the JetStream stream BEFORE the consumer starts, so the consumer's
	// tryJetStream finds an existing stream covering the subject and attaches to
	// it. Racing a CreateStream against the consumer's own AddStream made the
	// consumer create its own AEGIS_RUN_EVENTS and then fail its durable
	// subscribe with "no stream matches subject" - deterministic in the test.
	js, err := jetstream.New(ns.Client)
	if err != nil {
		t.Fatalf("jetstream.New: %v", err)
	}
	ctx, cancelJS := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancelJS()
	if _, err := js.CreateStream(ctx, jetstream.StreamConfig{
		Name:     "AEGIS_RUNS",
		Subjects: []string{"aegis.v1.*.run.>"},
	}); err != nil {
		t.Fatalf("CreateStream: %v", err)
	}

	cons, err := gateway.StartNatsConsumer(ns.ClientURL, hub, cluster.NewRunStateStore(), nil)
	if err != nil {
		t.Fatalf("StartNatsConsumer: %v", err)
	}
	defer cons.Close()

	// Publish to NATS.

	ev := map[string]any{
		"schema_version": "1.0",
		"event_id":       "evt_01J7Z8",
		"seq":            7,
		"workspace_id":   "ws_test",
		"task_id":        "tsk_x",
		"run_id":         runID,
		"type":           "run.output.delta",
	}
	data, _ := json.Marshal(ev)
	if err := ns.Publish("aegis.v1.ws_test.run.node_x."+runID+".output.delta", data); err != nil {
		t.Fatalf("publish: %v", err)
	}

	// Read from hub subscription.
	got := readOne(t, sub, 3*time.Second)
	if got.Seq != 7 {
		t.Errorf("seq: got %d want 7", got.Seq)
	}
	if got.Type != "run.output.delta" {
		t.Errorf("type: got %q want run.output.delta", got.Type)
	}
}

// embeddedNats wraps an in-process NATS server with a connected client.
type embeddedNats struct {
	ClientURL string
	Client    *nats.Conn
	Publish   func(subject string, data []byte) error
	Stop      func() error
}

// startEmbeddedNats spins up an in-process NATS server for tests.
// Uses github.com/nats-io/nats-server/v2 (test-only dependency).
func startEmbeddedNats(t *testing.T) (*embeddedNats, func()) {
	t.Helper()
	s, err := newEmbeddedNats()
	if err != nil {
		t.Skipf("embedded NATS unavailable: %v", err)
	}
	return s, func() { _ = s.Stop() }
}

// newEmbeddedNats starts an in-process NATS server on an ephemeral port.
//
// StoreDir MUST be a real directory, not "": with JetStream enabled and an
// empty store dir the server accepts AddStream but refuses every consumer
// create with "no stream matches subject" (nats-server 2.14), which silently
// degrades the consumer to ephemeral core NATS and loses replay on restart.
func newEmbeddedNats() (*embeddedNats, error) {
	storeDir, err := os.MkdirTemp("", "aegis-js-store")
	if err != nil {
		return nil, err
	}
	opts := &server.Options{
		Port:      -1,
		JetStream: true,
		StoreDir:  storeDir,
	}
	s, err := server.NewServer(opts)
	if err != nil {
		return nil, err
	}
	go s.Start()
	if !s.ReadyForConnections(5 * time.Second) {
		s.Shutdown()
		return nil, errNatsNotReady
	}
	nc, err := nats.Connect(s.ClientURL())
	if err != nil {
		s.Shutdown()
		return nil, err
	}
	return &embeddedNats{
		ClientURL: nc.ConnectedUrl(),
		Client:    nc,
		Stop:      func() error { s.Shutdown(); return os.RemoveAll(storeDir) },
		Publish:   func(subj string, data []byte) error { return nc.Publish(subj, data) },
	}, nil
}

func readOne(t *testing.T, ch <-chan stream.Event, timeout time.Duration) stream.Event {
	t.Helper()
	select {
	case ev := <-ch:
		return ev
	case <-time.After(timeout):
		t.Fatal("readOne: timeout")
	}
	return stream.Event{}
}

// TestNatsConsumerDurableReplayT2 proves the T2 contract: an event published
// while the gateway is DOWN is still delivered once the gateway restarts,
// because the durable JetStream consumer resumes from its last ack. This is the
// property a-review-2026-09-09 flagged as "confirmed, not disproven" - the
// previous fixture raced stream creation and never exercised restart replay.
//
// Sequence: consumer1 reads seq1 -> gateway "goes down" (consumer1 closes) ->
// seq2 is published while down (buffered in the stream) -> consumer2 restarts
// on the SAME durable name -> seq2 is replayed.
func TestNatsConsumerDurableReplayT2(t *testing.T) {
	ns, stop := startEmbeddedNats(t)
	defer stop()

	// Pre-create the stream, deterministic (see TestNatsConsumerFanout).
	js, err := jetstream.New(ns.Client)
	if err != nil {
		t.Fatalf("jetstream.New: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := js.CreateStream(ctx, jetstream.StreamConfig{
		Name:     "AEGIS_RUNS",
		Subjects: []string{"aegis.v1.*.run.>"},
	}); err != nil {
		t.Fatalf("CreateStream: %v", err)
	}

	runID := "run_t2"
	pub := func(seq int, typ string) {
		ev := map[string]any{
			"schema_version": "1.0", "event_id": "e", "seq": seq,
			"workspace_id": "w", "task_id": "t", "run_id": runID, "type": typ,
		}
		data, _ := json.Marshal(ev)
		if err := ns.Publish("aegis.v1.w.run.node."+runID+"."+typ, data); err != nil {
			t.Fatalf("publish: %v", err)
		}
	}

	// consumer 1 reads seq 1, then "goes down".
	hub1 := stream.NewHub()
	cons1, err := gateway.StartNatsConsumer(ns.ClientURL, hub1, cluster.NewRunStateStore(), nil)
	if err != nil {
		t.Fatalf("StartNatsConsumer(1): %v", err)
	}
	s1, c1 := hub1.Subscribe(runID, "", 100)
	pub(1, "started")
	if got := readOne(t, s1, 3*time.Second); got.Seq != 1 {
		t.Fatalf("consumer1: got seq %d want 1", got.Seq)
	}
	c1()
	cons1.Close() // gateway is down

	// seq 2 is published while the gateway is down -> must be buffered.
	pub(2, "output.delta")

	// consumer 2 restarts on the same durable -> seq 2 replays.
	hub2 := stream.NewHub()
	cons2, err := gateway.StartNatsConsumer(ns.ClientURL, hub2, cluster.NewRunStateStore(), nil)
	if err != nil {
		t.Fatalf("StartNatsConsumer(2): %v", err)
	}
	defer cons2.Close()
	s2, c2 := hub2.Subscribe(runID, "", 100)
	defer c2()
	if got := readOne(t, s2, 3*time.Second); got.Seq != 2 {
		t.Fatalf("T2 replay: got seq %d want 2 (event lost across gateway restart)", got.Seq)
	}
}
