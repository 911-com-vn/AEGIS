package gateway

import (
	"fmt"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nats-io/nats.go"

	"github.com/aegis/aegis/internal/cluster"
	"github.com/aegis/aegis/internal/stream"
)

// The gateways share one durable consumer, so each handles some of the events of
// a run. Whoever handles the last one must still hand on the whole output, also
// when the gateway that handled the first ones is gone.
func TestTwoGatewaysHandOnTheWholeOutput(t *testing.T) {
	t.Setenv("AEGIS_DEV_AUTH", "1")
	t.Setenv("AEGIS_DEV_ALLOW_PLAINTEXT_TAP", "1")
	first, url := startJSServer(t, true)
	port := first.Addr().(*net.TCPAddr).Port
	first.Shutdown()
	first.WaitForShutdown()
	serveJS(t, port, t.TempDir())

	var mu sync.Mutex
	ended := map[string][]string{}
	SetRunEventListener(func(ev RunEvent) {
		mu.Lock()
		ended[ev.RunID] = append(ended[ev.RunID], ev.OutputText)
		mu.Unlock()
	})
	t.Cleanup(func() { SetRunEventListener(nil) })
	runs := cluster.NewRunStateStore()
	gateway := func() *NatsConsumer {
		c, err := StartNatsConsumer(url, stream.NewHub(), runs, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(c.Close)
		return c
	}
	a := gateway()
	gateway()

	nc, err := nats.Connect(url)
	if err != nil {
		t.Fatal(err)
	}
	defer nc.Close()
	js, _ := nc.JetStream()
	eventually(t, "the stream", func() bool { _, err := js.ConsumerInfo(runEventsStream, runEventsConsumer); return err == nil })
	send := func(run string, n int, typ string) {
		t.Helper()
		data := fmt.Sprintf(`{"event_id":"evt_%s_%d","run_id":%q,"workspace_id":"ws","seq":%d,"type":%q,"line":"line %d"}`, run, n, run, n, typ, n)
		if _, err := js.Publish("aegis.v1.ws.run.node."+run+"."+typ, []byte(data)); err != nil {
			t.Fatal(err)
		}
	}
	check := func(run string, lines int) {
		t.Helper()
		eventually(t, "the end of "+run, func() bool { mu.Lock(); defer mu.Unlock(); return len(ended[run]) > 0 })
		time.Sleep(200 * time.Millisecond)
		var want strings.Builder
		for n := 1; n <= lines; n++ {
			fmt.Fprintf(&want, "line %d\n", n)
		}
		mu.Lock()
		defer mu.Unlock()
		if len(ended[run]) != 1 || ended[run][0] != want.String() {
			t.Fatalf("%s ended %d times, with %d of %d lines", run, len(ended[run]), strings.Count(ended[run][0], "\n"), lines)
		}
	}
	for n := 1; n <= 200; n++ {
		send("run_1", n, "stdout")
	}
	send("run_1", 201, "completed")
	check("run_1", 200)

	for n := 1; n <= 100; n++ {
		send("run_2", n, "stdout")
	}
	eventually(t, "the events to be handled", func() bool {
		info, err := js.ConsumerInfo(runEventsStream, runEventsConsumer)
		return err == nil && info.NumPending == 0 && info.NumAckPending == 0
	})
	a.Close()
	time.Sleep(200 * time.Millisecond)
	send("run_2", 101, "stdout")
	send("run_2", 102, "completed")
	check("run_2", 101)
}
