package gateway

import (
	"strconv"
	"testing"

	"github.com/aegis/aegis/internal/budget"
	"github.com/aegis/aegis/internal/cluster"
	"github.com/aegis/aegis/internal/stream"
)

type countingObserver struct{ n int }

func (o *countingObserver) Observe(budget.RunEvent) { o.n++ }

func TestRepeatedEventIsCountedOnce(t *testing.T) {
	o := &countingObserver{}
	c := &NatsConsumer{hub: stream.NewHub(), runStore: cluster.NewRunStateStore(), observer: o}
	for _, id := range []string{"evt_1", "evt_1", "evt_2", "", ""} {
		c.publishToHub([]byte(`{"event_id":"` + id + `","run_id":"run_1","task_id":"tsk_1","workspace_id":"ws","seq":1,"type":"stdout"}`))
	}
	if o.n != 4 {
		t.Fatalf("observed %d events, want 4", o.n)
	}
}

func TestRecentIDsStaysBounded(t *testing.T) {
	var r recentIDs
	for i := range 3 * recentIDsMax {
		if !r.add(strconv.Itoa(i)) {
			t.Fatalf("%d was new", i)
		}
	}
	if n := len(r.cur) + len(r.old); n > 2*recentIDsMax {
		t.Fatalf("remembers %d", n)
	}
	if r.add(strconv.Itoa(3*recentIDsMax-1)) || r.add(strconv.Itoa(2*recentIDsMax)) {
		t.Fatal("recent IDs forgotten")
	}
}

func TestDispatchIsNotShownToWatchers(t *testing.T) {
	o := &countingObserver{}
	c := &NatsConsumer{hub: stream.NewHub(), runStore: cluster.NewRunStateStore(), observer: o}
	events, stop := c.hub.Subscribe("run_1", "", 4)
	defer stop()
	c.publishToHub([]byte(`{"run_id":"run_1","workspace_id":"ws","prompt":"p","run_token":"secret"}`))
	select {
	case ev := <-events:
		t.Fatalf("watchers got %v", ev)
	default:
	}
	if o.n != 0 {
		t.Fatal("a dispatch counted as an event")
	}
}
