package stream

import (
	"context"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
)

type redisServer struct {
	t    *testing.T
	addr string
	cmd  *exec.Cmd
}

func startRedis(t *testing.T) *redisServer {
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
	s := &redisServer{t: t, addr: l.Addr().String()}
	_ = l.Close()
	s.start()
	t.Cleanup(s.stop)
	return s
}

func (s *redisServer) start() {
	s.t.Helper()
	_, port, _ := net.SplitHostPort(s.addr)
	s.cmd = exec.Command("redis-server", "--bind", "127.0.0.1", "--port", port, "--save", "", "--appendonly", "no")
	if err := s.cmd.Start(); err != nil {
		s.t.Fatal(err)
	}
	c := redis.NewClient(&redis.Options{Addr: s.addr})
	defer c.Close()
	until(s.t, "redis", func() bool { return c.Ping(context.Background()).Err() == nil })
}

func (s *redisServer) stop() {
	if s.cmd != nil {
		_ = s.cmd.Process.Kill()
		_ = s.cmd.Wait()
		s.cmd = nil
	}
}

func (s *redisServer) client() *redis.Client {
	c := redis.NewClient(&redis.Options{Addr: s.addr})
	s.t.Cleanup(func() { _ = c.Close() })
	return c
}

func until(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(15 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("timed out: %s", what)
}

func sharedHub(t *testing.T, addr string) *Hub {
	t.Helper()
	h, err := NewSharedHub(addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(h.Shutdown)
	return h
}

// event is what the feed makes of the n-th event of a run.
func event(run string, n int) Event {
	return Event{RunID: run, Seq: n, Type: "stdout", Data: []byte(fmt.Sprintf(`{"n":%d}`, n)),
		ID: fmt.Sprintf("evt_%s_%d", run, n), Source: "s1", SourceSeq: uint64(n)}
}

func publish(h *Hub, run string, from, to int) {
	for n := from; n <= to; n++ {
		h.Publish(event(run, n))
	}
}

// numbers reads count events and returns what is in them. Ids have to grow.
func numbers(t *testing.T, ch <-chan Event, count int) []int {
	t.Helper()
	var out []int
	last := 0
	timeout := time.After(15 * time.Second)
	for len(out) < count {
		select {
		case ev, ok := <-ch:
			if !ok {
				t.Fatalf("the stream ended after %v", out)
			}
			if ev.Seq <= last {
				t.Fatalf("id %d after %d", ev.Seq, last)
			}
			last = ev.Seq
			n := -1
			_, _ = fmt.Sscanf(string(ev.Data), `{"n":%d}`, &n)
			out = append(out, n)
		case <-timeout:
			t.Fatalf("got only %v, want %d events", out, count)
		}
	}
	return out
}

func nothingMore(t *testing.T, ch <-chan Event) {
	t.Helper()
	select {
	case ev, ok := <-ch:
		t.Fatalf("unexpected %+v %s (open: %v)", ev, ev.Data, ok)
	case <-time.After(2 * readEvery):
	}
}

func count(from, to int) []int {
	var out []int
	for ; from <= to; from++ {
		out = append(out, from)
	}
	return out
}

func same(t *testing.T, got, want []int) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func fastReads(t *testing.T) {
	old := readEvery
	readEvery = 50 * time.Millisecond
	t.Cleanup(func() { readEvery = old })
}

func TestResumeThroughTheOtherGateway(t *testing.T) {
	r := startRedis(t)
	a, b := sharedHub(t, r.addr), sharedHub(t, r.addr)

	onA, stop := a.Subscribe("run_1", "", 0)
	publish(a, "run_1", 1, 5)
	same(t, numbers(t, onA, 5), count(1, 5))
	stop()
	publish(a, "run_1", 6, 9)
	a.Shutdown() // the gateway dies

	onB, stopB := b.Subscribe("run_1", "5", 0)
	defer stopB()
	same(t, numbers(t, onB, 4), count(6, 9))
	publish(b, "run_1", 10, 12)
	same(t, numbers(t, onB, 3), count(10, 12))
	nothingMore(t, onB)
}

// Each gateway offers every event, one of them late.
func TestBothGatewaysStoreEveryEventOnce(t *testing.T) {
	fastReads(t)
	r := startRedis(t)
	a, b := sharedHub(t, r.addr), sharedHub(t, r.addr)
	onA, stopA := a.Subscribe("run_1", "", 1000)
	defer stopA()
	onB, stopB := b.Subscribe("run_1", "", 1000)
	defer stopB()

	var wg sync.WaitGroup
	for _, h := range []*Hub{a, b} {
		wg.Go(func() { publish(h, "run_1", 1, 300) })
	}
	wg.Wait()
	publish(b, "run_1", 1, 300)
	sent := event("run_1", 7) // the node sent it again, NATS took it as new
	sent.SourceSeq = 301
	a.Publish(sent)

	same(t, numbers(t, onA, 300), count(1, 300))
	same(t, numbers(t, onB, 300), count(1, 300))
	nothingMore(t, onA)
	nothingMore(t, onB)
	if got := b.StoredUpTo("s1"); got != 301 {
		t.Fatalf("stored up to %d", got)
	}
	if got := b.StoredUpTo("s2"); got != 0 {
		t.Fatalf("another NATS stream is stored up to %d", got)
	}
}

func TestEventMadeByOneGatewayReachesAll(t *testing.T) {
	fastReads(t)
	r := startRedis(t)
	a, b := sharedHub(t, r.addr), sharedHub(t, r.addr)
	onB, stop := b.Subscribe("run_1", "", 0)
	defer stop()
	publish(a, "run_1", 1, 2)
	a.PublishLocal("run_1", "orphaned", []byte(`{"n":100}`))
	publish(a, "run_1", 3, 4)
	same(t, numbers(t, onB, 5), []int{1, 2, 100, 3, 4})
}

func TestOneReaderForAllClientsOfARun(t *testing.T) {
	r := startRedis(t)
	a, b := sharedHub(t, r.addr), sharedHub(t, r.addr)
	publish(a, "run_1", 1, 3)
	var stops []func()
	for range 20 {
		ch, stop := b.Subscribe("run_1", "", 0)
		stops = append(stops, stop)
		same(t, numbers(t, ch, 3), count(1, 3))
	}
	info := r.client().Info(context.Background(), "commandstats").Val()
	calls := -1
	for _, line := range strings.Split(info, "\n") {
		_, _ = fmt.Sscanf(line, "cmdstat_xrange:calls=%d,", &calls)
	}
	if calls < 1 || calls > 3 { // the first read, and a tick or two
		t.Fatalf("%d reads for 20 clients", calls)
	}
	for _, stop := range stops {
		stop()
		stop() // harmless
	}
	if n := b.ActiveRuns(); n != 0 {
		t.Fatalf("%d runs still followed", n)
	}
}

func TestKeptEventsAreBoundedAndExpire(t *testing.T) {
	r := startRedis(t)
	h := sharedHub(t, r.addr)
	h.shared.log.keep = 10
	c, ctx := r.client(), context.Background()
	keys := []string{"aegis:run-events:{run_1}", "aegis:run-events:{run_1}:state", "aegis:run-events:{run_1}:ids"}
	publish(h, "run_1", 1, 50)
	for _, k := range keys {
		if ttl := c.PTTL(ctx, k).Val(); ttl < liveKeep-time.Minute || ttl > liveKeep {
			t.Fatalf("%s is kept for %s while the run lives", k, ttl)
		}
	}
	if n := c.ZCard(ctx, keys[2]).Val(); n > 20 {
		t.Fatalf("%d event ids kept", n)
	}
	// What is gone is gone: the client goes on with the oldest event there is.
	ch, stop := h.Subscribe("run_1", "5", 0)
	defer stop()
	same(t, numbers(t, ch, 10), count(41, 50))

	last := event("run_1", 51)
	last.End = true
	h.Publish(last)
	publish(h, "run_1", 52, 52)
	same(t, numbers(t, ch, 1), []int{51})
	nothingMore(t, ch)
	for _, k := range keys {
		if ttl := c.PTTL(ctx, k).Val(); ttl <= 0 || ttl > endedKeep {
			t.Fatalf("%s is kept for %s after the end", k, ttl)
		}
	}
	if got := h.Retained("run_1"); len(got) != 10 || got[9].Seq != 51 {
		t.Fatalf("retained %+v", got)
	}
}

func TestSlowClientGetsAMarker(t *testing.T) {
	r := startRedis(t)
	h := sharedHub(t, r.addr)
	slow, stop := h.Subscribe("run_1", "", 3)
	defer stop()
	publish(h, "run_1", 1, 50)
	until(t, "a marker", func() bool { return h.lastWatched("run_1") == 50 })
	for range 3 {
		if ev := <-slow; ev.Type == EventTypeCollapsed {
			return
		}
	}
	t.Fatal("no marker")
}

func TestWithoutRedis(t *testing.T) {
	fastReads(t)
	var mu sync.Mutex
	var logged strings.Builder
	log.SetOutput(writerFunc(func(p []byte) (int, error) {
		mu.Lock()
		defer mu.Unlock()
		return logged.Write(p)
	}))
	t.Cleanup(func() { log.SetOutput(os.Stderr) })

	r := startRedis(t)
	a, b := sharedHub(t, r.addr), sharedHub(t, r.addr)
	onA, stopA := a.Subscribe("run_1", "", 0)
	defer stopA()
	publish(a, "run_1", 1, 10)
	same(t, numbers(t, onA, 10), count(1, 10))

	r.stop()
	start := time.Now()
	publish(a, "run_1", 11, 30)
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("20 events took %s", d)
	}
	same(t, numbers(t, onA, 20), count(11, 30))
	resumed, stopR := a.Subscribe("run_1", "25", 0)
	defer stopR()
	same(t, numbers(t, resumed, 5), count(26, 30))
	mu.Lock()
	if n := strings.Count(logged.String(), "Redis fails"); n != 1 {
		t.Errorf("logged %d times:\n%s", n, logged.String())
	}
	mu.Unlock()

	r.start() // empty
	until(t, "Redis to be used again", func() bool { return !a.shared.down.Load() })
	publish(a, "run_1", 31, 33)
	same(t, numbers(t, onA, 3), count(31, 33))
	same(t, numbers(t, resumed, 3), count(31, 33))
	nothingMore(t, onA)

	// What came during the outage is there for the other gateway, same ids.
	onB, stopB := b.Subscribe("run_1", "28", 0)
	defer stopB()
	same(t, numbers(t, onB, 5), count(29, 33))
	nothingMore(t, onB)
}

// Redis goes away in the middle of a stream that both gateways feed.
func TestRedisRestartsUnderLoad(t *testing.T) {
	fastReads(t)
	r := startRedis(t)
	a, b := sharedHub(t, r.addr), sharedHub(t, r.addr)
	onA, stopA := a.Subscribe("run_1", "", 1000)
	defer stopA()
	onB, stopB := b.Subscribe("run_1", "", 1000)
	defer stopB()
	var wg sync.WaitGroup
	for i, h := range []*Hub{a, b} {
		wg.Go(func() {
			for n := 1; n <= 400; n++ {
				h.Publish(event("run_1", n))
				time.Sleep(time.Duration(4+i) * time.Millisecond)
			}
		})
	}
	time.Sleep(500 * time.Millisecond)
	r.stop()
	time.Sleep(300 * time.Millisecond)
	r.start()
	wg.Wait()
	same(t, numbers(t, onA, 400), count(1, 400))
	same(t, numbers(t, onB, 400), count(1, 400))
	nothingMore(t, onA)
	nothingMore(t, onB)
}

func TestResumeOverHTTP(t *testing.T) {
	r := startRedis(t)
	a, b := sharedHub(t, r.addr), sharedHub(t, r.addr)
	publish(a, "run_1", 1, 3)
	srv := httptest.NewServer(NewHandler(b).FromHTTPHandler("run_1"))
	defer srv.Close()
	req, _ := http.NewRequest(http.MethodGet, srv.URL, nil)
	req.Header.Set("Last-Event-ID", "2")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	want := "id: 3\nevent: stdout\ndata: {\"n\":3}\n\n"
	got := make([]byte, len(want))
	if _, err := io.ReadFull(resp.Body, got); err != nil || string(got) != want {
		t.Fatalf("got %q, %v", got, err)
	}
}

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }
