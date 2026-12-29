package gateway

import (
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"sync"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/budget"
	"github.com/aegis/aegis/internal/cluster"
	"github.com/aegis/aegis/internal/stream"
	"github.com/nats-io/nats.go"
)

func startRedis(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("redis-server"); err != nil {
		if os.Getenv("AEGIS_REQUIRE_REDIS") != "" {
			t.Fatal(err)
		}
		t.Skip("redis-server is not installed")
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	_ = l.Close()
	_, port, _ := net.SplitHostPort(addr)
	cmd := exec.Command("redis-server", "--bind", "127.0.0.1", "--port", port, "--save", "", "--appendonly", "no")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	eventually(t, "redis", func() bool {
		c, err := net.Dial("tcp", addr)
		if err == nil {
			_ = c.Close()
		}
		return err == nil
	})
	return addr
}

type total struct {
	mu sync.Mutex
	n  int
}

func (o *total) Observe(budget.RunEvent) { o.mu.Lock(); o.n++; o.mu.Unlock() }
func (o *total) get() int                { o.mu.Lock(); defer o.mu.Unlock(); return o.n }

// expectSeqs reads the events from..to, each once and in order.
func expectSeqs(t *testing.T, who string, ch <-chan stream.Event, from, to int) {
	t.Helper()
	timeout := time.After(30 * time.Second)
	for want := from; want <= to; want++ {
		select {
		case ev := <-ch:
			if ev.Seq != want || ev.Type == stream.EventTypeCollapsed {
				t.Fatalf("%s got %d (%s), want %d", who, ev.Seq, ev.Type, want)
			}
		case <-timeout:
			t.Fatalf("%s waits for %d", who, want)
		}
	}
}

func TestTwoGatewaysShowEveryEventInOrder(t *testing.T) {
	redisAddr := startRedis(t)
	first, url := startJSServer(t, true)
	port := first.Addr().(*net.TCPAddr).Port
	first.Shutdown()
	first.WaitForShutdown()
	dir := t.TempDir()
	srv := serveJS(t, port, dir)

	charged := &total{}
	gateway := func() (*stream.Hub, *NatsConsumer) {
		hub := newRunHub(redisAddr)
		t.Cleanup(hub.Shutdown)
		c, err := StartNatsConsumer(url, hub, cluster.NewRunStateStore(), charged)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(c.Close)
		eventually(t, "the feed", c.feeding.Load)
		return hub, c
	}
	hubA, a := gateway()
	hubB, _ := gateway()

	nc, err := nats.Connect(url, nats.MaxReconnects(-1), nats.ReconnectWait(50*time.Millisecond))
	if err != nil {
		t.Fatal(err)
	}
	defer nc.Close()
	js, _ := nc.JetStream()
	send := func(from, to int, typ string) {
		t.Helper()
		for n := from; n <= to; n++ {
			data := fmt.Sprintf(`{"event_id":"evt_%d","run_id":"run_1","workspace_id":"ws","seq":%d,"type":%q}`, n, n, typ)
			eventually(t, "NATS to take an event", func() bool {
				_, err := js.Publish("aegis.v1.ws.run.node.run_1."+typ, []byte(data))
				return err == nil
			})
		}
	}
	onA, stopA := hubA.Subscribe("run_1", "", 2000)
	defer stopA()
	onB, stopB := hubB.Subscribe("run_1", "", 2000)
	defer stopB()

	send(1, 400, "stdout")
	expectSeqs(t, "A", onA, 1, 400)
	expectSeqs(t, "B", onB, 1, 400)
	eventually(t, "every event to be charged", func() bool { return charged.get() >= 400 })
	if n := charged.get(); n != 400 {
		t.Fatalf("charged %d events", n)
	}

	// NATS restarts, then a gateway dies and its client goes to the other.
	srv.Shutdown()
	srv.WaitForShutdown()
	serveJS(t, port, dir)
	send(401, 450, "stdout")
	expectSeqs(t, "A", onA, 401, 450)
	a.Close()
	hubA.Shutdown()
	send(451, 500, "stdout")
	expectSeqs(t, "B", onB, 401, 500)
	resumed, stop := hubB.Subscribe("run_1", "450", 0)
	defer stop()
	expectSeqs(t, "the client of A", resumed, 451, 500)

	// A new gateway knows what came before it.
	hubC, _ := gateway()
	send(501, 501, "completed")
	onC, stopC := hubC.Subscribe("run_1", "490", 0)
	defer stopC()
	expectSeqs(t, "C", onC, 491, 501)
	if got := hubC.Retained("run_1"); len(got) != 501 || !got[500].End {
		t.Fatalf("%d events retained", len(got))
	}
}

// All gateways are down while events arrive.
func TestFeedGoesOnWhereTheLastGatewayStopped(t *testing.T) {
	redisAddr := startRedis(t)
	srv, url := startJSServer(t, true)
	defer srv.Shutdown()
	nc, err := nats.Connect(url)
	if err != nil {
		t.Fatal(err)
	}
	defer nc.Close()
	js, _ := nc.JetStream()
	send := func(n int) {
		t.Helper()
		if _, err := js.Publish("aegis.v1.ws.run.node.run_1.stdout", []byte(fmt.Sprintf(`{"event_id":"evt_%d","run_id":"run_1","workspace_id":"ws","seq":%d,"type":"stdout"}`, n, n)), nats.Context(context.Background())); err != nil {
			t.Fatal(err)
		}
	}
	for round := range 3 {
		hub := newRunHub(redisAddr)
		c, err := StartNatsConsumer(url, hub, cluster.NewRunStateStore(), nil)
		if err != nil {
			t.Fatal(err)
		}
		eventually(t, "the feed", c.feeding.Load)
		if round > 0 {
			ch, stop := hub.Subscribe("run_1", "", 0)
			expectSeqs(t, "the client", ch, 1, 2*round)
			stop()
		}
		send(2*round + 1)
		eventually(t, "the event", func() bool { return len(hub.Retained("run_1")) == 2*round+1 })
		c.Close()
		hub.Shutdown()
		send(2*round + 2)
	}
}
