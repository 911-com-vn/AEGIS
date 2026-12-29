package main

import (
	"context"
	"encoding/json"
	"log"
	"sync"
	"time"

	"github.com/aegis/aegis/internal/budget"
	"github.com/aegis/aegis/internal/cluster"
	"github.com/aegis/aegis/internal/metrics"
	"github.com/aegis/aegis/internal/queue"
	"github.com/aegis/aegis/internal/stream"
)

const (
	// nodeLostAfter is three missed heartbeats (arch 11.1).
	nodeLostAfter = 30 * time.Second
	// forgetRunAfter drops runs whose end was never reported.
	forgetRunAfter = 24 * time.Hour
	// unheardAfter is how long a node has to report a first event of a run it
	// took. By then it no longer asks for it (node-daemon/dispatch_claim.mjs).
	unheardAfter = 65 * time.Minute
)

type watchedRun struct {
	nodeID string
	seen   time.Time // last event, or the dispatch
	heard  bool      // the node reported something
	lost   bool
}

// runWatch notices runs whose node is gone. Such a run is marked orphaned, not
// failed: it may still be working, and its next event puts it back.
type runWatch struct {
	next budget.RunObserver

	mu   sync.Mutex
	runs map[string]watchedRun

	// shared, when set, finds and marks the lost runs of all gateways. This one
	// sees only some of the events and dispatches, so it does not judge itself.
	shared func(ctx context.Context) ([]string, error)
}

func newRunWatch(next budget.RunObserver) *runWatch {
	return &runWatch{next: next, runs: map[string]watchedRun{}}
}

// Observe implements budget.RunObserver.
func (w *runWatch) Observe(ev budget.RunEvent) {
	if w.next != nil {
		w.next.Observe(ev)
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	r, ok := w.runs[ev.RunID]
	if !ok {
		return
	}
	if budget.IsTerminal(ev.Type) {
		delete(w.runs, ev.RunID)
		return
	}
	r.seen, r.heard, r.lost = time.Now(), true, false
	w.runs[ev.RunID] = r
}

func (w *runWatch) placed(runID, nodeID string, now time.Time) {
	if w.shared != nil {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.runs[runID] = watchedRun{nodeID: nodeID, seen: now}
}

func (w *runWatch) unplaced(runID string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	delete(w.runs, runID)
}

// lost returns the runs that newly count as orphaned: their node is offline and
// neither has been heard from for nodeLostAfter, or the node never began.
func (w *runWatch) lost(reg *cluster.Registry, now time.Time) []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	var out []string
	for id, r := range w.runs {
		if now.Sub(r.seen) > forgetRunAfter {
			delete(w.runs, id)
			continue
		}
		if !r.lost && !r.heard && now.Sub(r.seen) > unheardAfter {
			r.lost = true
			w.runs[id] = r
			out = append(out, id)
			continue
		}
		n, ok := reg.Get(r.nodeID)
		if r.lost || !ok || n.Online || now.Sub(n.LastHeartbeat) < nodeLostAfter || now.Sub(r.seen) < nodeLostAfter {
			continue
		}
		r.lost = true
		w.runs[id] = r
		out = append(out, id)
	}
	return out
}

// sweep marks lost runs orphaned and tells whoever is watching them.
func (w *runWatch) sweep(reg *cluster.Registry, runs cluster.RunStore, hub *stream.Hub, now time.Time) {
	for _, id := range reg.SweepOffline(nodeLostAfter) {
		log.Printf("gatewayd: node %s offline: no heartbeat for %s", id, nodeLostAfter)
	}
	lost := w.lost(reg, now)
	if w.shared != nil {
		var err error
		if lost, err = w.shared(context.Background()); err != nil {
			log.Printf("gatewayd: looking for lost runs: %v", err)
		}
	}
	for _, id := range lost {
		if w.shared == nil {
			if status, ok := runs.Get(id); !ok || cluster.Terminal(status) {
				continue
			}
			runs.SetRecord(cluster.RunRecord{RunID: id, Status: cluster.RunOrphaned})
		}
		metrics.Default.RunsFinished.WithLabelValues("orphaned").Inc()
		log.Printf("gatewayd: run %s orphaned: its node is gone", id)
		if hub != nil {
			data, _ := json.Marshal(map[string]string{"run_id": id, "type": "orphaned", "occurred_at": now.UTC().Format(time.RFC3339Nano),
				"error": "lost contact with the node; the run may still be working"})
			hub.PublishLocal(id, "orphaned", data)
		}
	}
}

func (w *runWatch) run(ctx context.Context, reg *cluster.Registry, runs cluster.RunStore, hub *stream.Hub) {
	tick := time.NewTicker(10 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-tick.C:
			w.sweep(reg, runs, hub, now)
		}
	}
}

// publisher notes which node each run was sent to.
func (w *runWatch) publisher(inner queue.DispatchPublisher) queue.DispatchPublisher {
	return watchedPublisher{inner: inner, watch: w}
}

type watchedPublisher struct {
	inner queue.DispatchPublisher
	watch *runWatch
}

func (p watchedPublisher) PublishDispatch(ctx context.Context, nodeID string, t queue.DispatchTask) error {
	// Before the publish, so that a quick run cannot end first.
	p.watch.placed(t.RunID, nodeID, time.Now())
	err := p.inner.PublishDispatch(ctx, nodeID, t)
	if err != nil {
		// Still queued: it must not be orphaned along with a node it is not on.
		p.watch.unplaced(t.RunID)
	}
	return err
}
