package router

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	natsserver "github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"
)

// JetStream records run subjects and answers any request on them, so the
// gateway must not mistake that answer for the node's.
func TestInterruptWaitsForTheNodeNotJetStream(t *testing.T) {
	srv, err := natsserver.NewServer(&natsserver.Options{Host: "127.0.0.1", Port: -1, JetStream: true, StoreDir: t.TempDir(), NoSigs: true})
	if err != nil {
		t.Fatal(err)
	}
	srv.Start()
	defer srv.Shutdown()
	if !srv.ReadyForConnections(10 * time.Second) {
		t.Fatal("nats not ready")
	}
	conn, err := nats.Connect(srv.ClientURL())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	js, _ := conn.JetStream()
	if _, err := js.AddStream(&nats.StreamConfig{Name: "RUNS", Subjects: []string{"aegis.v1.*.run.>"}}); err != nil {
		t.Fatal(err)
	}
	a := &natsConnAdapter{conn: conn}

	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	if ok, err := a.interrupt(ctx, "ws_1", "run_1"); ok || !errors.Is(err, errInterruptNoAnswer) {
		t.Fatalf("without a node: ok=%v err=%v", ok, err)
	}

	for _, answer := range []string{"interrupted", "not_interruptible"} {
		sub, err := conn.Subscribe("aegis.v1.*.run.interrupt", func(m *nats.Msg) {
			var p map[string]string
			_ = json.Unmarshal(m.Data, &p)
			if p["interrupt"] == "run_1" {
				_ = conn.Publish(p["reply_to"], []byte(answer))
			}
		})
		if err != nil {
			t.Fatal(err)
		}
		ok, err := a.interrupt(context.Background(), "ws_1", "run_1")
		if err != nil || ok != (answer == "interrupted") {
			t.Fatalf("%s: ok=%v err=%v", answer, ok, err)
		}
		_ = sub.Unsubscribe()
	}
}
