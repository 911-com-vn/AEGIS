package gateway

import (
	"fmt"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/budget"
	"github.com/aegis/aegis/internal/cluster"
	"github.com/aegis/aegis/internal/stream"
	natsd "github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"
)

type runIDs struct {
	mu   sync.Mutex
	seen map[string]int
}

func (r *runIDs) Observe(ev budget.RunEvent) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.seen[ev.RunID]++
}

func (r *runIDs) count(id string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.seen[id]
}

func serveJS(t *testing.T, port int, dir string) *natsd.Server {
	t.Helper()
	srv, err := natsd.NewServer(&natsd.Options{Host: "127.0.0.1", Port: port, JetStream: true, StoreDir: dir, NoLog: true, NoSigs: true})
	if err != nil {
		t.Fatal(err)
	}
	go srv.Start()
	t.Cleanup(srv.Shutdown)
	if !srv.ReadyForConnections(5 * time.Second) {
		t.Fatal("nats-server not ready")
	}
	return srv
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("timed out: %s", what)
}

// The gateway starts first, and later NATS comes back without its data.
func TestConsumerStartsWithoutNATSAndSurvivesALostStore(t *testing.T) {
	first, url := startJSServer(t, true)
	port := first.Addr().(*net.TCPAddr).Port
	first.Shutdown()
	first.WaitForShutdown()

	seen := &runIDs{seen: map[string]int{}}
	c, err := StartNatsConsumer(url, stream.NewHub(), cluster.NewRunStateStore(), seen)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()

	for round := range 2 {
		srv := serveJS(t, port, t.TempDir())
		nc, err := nats.Connect(url)
		if err != nil {
			t.Fatal(err)
		}
		js, _ := nc.JetStream()
		eventually(t, "the durable consumer", func() bool {
			_, err := js.ConsumerInfo(runEventsStream, runEventsConsumer)
			return err == nil
		})
		id := fmt.Sprintf("run_%d", round)
		if _, err := js.Publish("aegis.v1.ws.run.node."+id+".started", []byte(`{"event_id":"evt_`+id+`","run_id":"`+id+`","workspace_id":"ws","seq":1,"type":"started"}`)); err != nil {
			t.Fatal(err)
		}
		eventually(t, "the event of "+id, func() bool { return seen.count(id) == 1 })
		nc.Close()
		srv.Shutdown()
		srv.WaitForShutdown()
	}
}

func TestConsumerWithoutJetStream(t *testing.T) {
	srv, url := startJSServer(t, false)
	defer srv.Shutdown()
	seen := &runIDs{seen: map[string]int{}}
	c, err := StartNatsConsumer(url, stream.NewHub(), cluster.NewRunStateStore(), seen)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	nc, err := nats.Connect(url)
	if err != nil {
		t.Fatal(err)
	}
	defer nc.Close()
	eventually(t, "an event over core NATS", func() bool {
		_ = nc.Publish("aegis.v1.ws.run.node.run_1.started", []byte(`{"run_id":"run_1","workspace_id":"ws","seq":1,"type":"started"}`))
		return seen.count("run_1") > 0
	})
}
