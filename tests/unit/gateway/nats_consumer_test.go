package gateway

import (
	"context"
	"encoding/json"
	"errors"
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
	cons, err := gateway.StartNatsConsumer(ns.ClientURL, hub, cluster.NewRunStateStore(), nil)
	if err != nil {
		t.Fatalf("StartNatsConsumer: %v", err)
	}
	defer cons.Close()

	runID := "run_nats_test"
	sub, cancel := hub.Subscribe(runID, "", 100)
	defer cancel()

	// Publish to NATS.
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
func newEmbeddedNats() (*embeddedNats, error) {
	opts := &server.Options{
		Port:      -1,
		JetStream: true,
		StoreDir:  "",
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
		Stop:      func() error { s.Shutdown(); return nil },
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
