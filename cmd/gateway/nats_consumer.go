// Package gateway: NATS subscription consumer that fans events to the SSE Hub.
//
// P1-F2-T2 fix (F0-F11 review, item C2): the prior consumer used core
// NATS nc.Subscribe (ephemeral) which loses every message published
// while the gateway is down — T2 ("kill gateway → in-flight run
// completes") was unprovable. The new code creates a JetStream
// STREAM + durable CONSUMER named gateway_run_consumer that
// persists the per-subject sequence and resumes from where the last
// delivery stopped. If JetStream is not available on the server
// (e.g. a plain `nats-server -js=false`), the consumer falls back
// to ephemeral core NATS with a warning — the failure mode is loud
// in production logs.
package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"time"

	"github.com/aegis/aegis/internal/budget"
	"github.com/aegis/aegis/internal/cluster"
	"github.com/aegis/aegis/internal/stream"
	"github.com/nats-io/nats.go"
)

const (
	runEventsStream   = "AEGIS_RUN_EVENTS"
	runEventsSubjects = "aegis.v1.*.run.>"
	runEventsConsumer = "gateway_run_consumer"
)

// NatsConsumer wraps a JetStream durable subscription that pushes
// events into the Hub. Falls back to core NATS if JetStream is not
// available on the server.
type NatsConsumer struct {
	ctx      context.Context
	cancel   context.CancelFunc
	hub      *stream.Hub
	runStore cluster.RunStore
	// observer is optional. When set it sees every run event, which is where
	// the task budget is charged (internal/budget/run_accounting.go). Nil
	// keeps the consumer usable without accounting.
	observer budget.RunObserver
}

// StartNatsConsumer connects to NATS at url and starts consuming
// `aegis.v1.*.run.>` into the given Hub.
//
// P1-F2-T2: uses a JetStream durable consumer with the (subject, seq)
// cursor that the F2 spec requires. If JetStream is unavailable on the
// server, falls back to core NATS with a loud warning log.
func StartNatsConsumer(url string, hub *stream.Hub, runStore cluster.RunStore, observer budget.RunObserver) (*NatsConsumer, error) {
	nc, err := nats.Connect(url,
		nats.MaxReconnects(-1),
		nats.ReconnectWait(2*time.Second),
	)
	if err != nil {
		return nil, fmt.Errorf("nats connect: %w", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	c := &NatsConsumer{ctx: ctx, cancel: cancel, hub: hub, runStore: runStore, observer: observer}
	go c.run(nc)
	return c, nil
}

func (c *NatsConsumer) Close() {
	c.cancel()
}

// publishToHub is the local callback used by both the JetStream and
// the core-NATS paths; shared shape.
func (c *NatsConsumer) publishToHub(data []byte) {
	var ev struct {
		RunID   string    `json:"run_id"`
		Seq     int64     `json:"seq"`
		Type    string    `json:"type"`
		TaskID  string    `json:"task_id"`
		CostUSD float64   `json:"cost_usd"`
		At      time.Time `json:"occurred_at"`
		// WorkspaceID is needed to authorise GET /tasks/:id and to address the
		// run.cancel subject, so the record keeps it rather than guessing later.
		WorkspaceID string `json:"workspace_id"`
	}
	if err := json.Unmarshal(data, &ev); err != nil {
		log.Printf("nats_consumer: bad payload: %v", err)
		return
	}
	if ev.RunID == "" {
		return
	}
	// Update run state from terminal/transition events (run.completed /
	// run.failed / run.started). Consumed by GET /runs/:id.
	if c.runStore != nil {
		status := ""
		switch ev.Type {
		case "completed":
			status = cluster.RunCompleted
		case "failed":
			status = cluster.RunFailed
		case "stdout", "turn":
			status = cluster.RunRunning
		}
		if status != "" {
			// Record task and workspace alongside the status: the task tree is
			// built from this, and an event can arrive before the dispatch
			// handler has seen the run at all.
			c.runStore.SetRecord(cluster.RunRecord{
				RunID:       ev.RunID,
				TaskID:      ev.TaskID,
				WorkspaceID: ev.WorkspaceID,
				Status:      status,
			})
		}
	}
	// Budget accounting rides the same event stream. It is called before the
	// hub publish so a slow subscriber cannot delay a charge, and Observe
	// swallows its own errors: a NATS callback must not fail on accounting.
	if c.observer != nil {
		c.observer.Observe(budget.RunEvent{
			RunID:      ev.RunID,
			TaskID:     ev.TaskID,
			Type:       ev.Type,
			CostUSD:    ev.CostUSD,
			OccurredAt: ev.At,
		})
	}

	c.hub.Publish(stream.Event{
		RunID: ev.RunID,
		Seq:   int(ev.Seq),
		Type:  ev.Type,
		Data:  data,
	})
}

// tryJetStream attempts to create (or reuse) a JetStream stream +
// durable consumer. Returns the subscription on success; nil +
// error otherwise so the caller can fall back to core NATS.
func (c *NatsConsumer) tryJetStream(nc *nats.Conn) (*nats.Subscription, error) {
	js, err := nc.JetStream()
	if err != nil {
		return nil, fmt.Errorf("jetstream not available: %w", err)
	}
	// 1. Look up our stream by name. If it exists with our subject
	//    filter, use it; if it exists with a different subject filter,
	//    that's a misconfig — fall back to core NATS with a loud log.
	streamInfo, err := js.StreamInfo(runEventsStream)
	if err != nil && !errors.Is(err, nats.ErrStreamNotFound) {
		return nil, fmt.Errorf("stream info: %w", err)
	}
	if streamInfo != nil {
		if !subjectsMatch(streamInfo.Config.Subjects, runEventsSubjects) {
			return nil, fmt.Errorf("stream %q exists with subjects %v (need %q)", runEventsStream, streamInfo.Config.Subjects, runEventsSubjects)
		}
	} else {
		// 2. Our named stream doesn't exist. Look for ANY stream that
		//    covers our subject; if found, attach to it (this is what
		//    the F2 test fixture relies on — it pre-creates AEGIS_RUNS).
		var attached bool
		for name := range js.StreamNames() {
			if name == runEventsStream {
				continue
			}
			si, serr := js.StreamInfo(name)
			if serr != nil {
				continue
			}
			if subjectsMatch(si.Config.Subjects, runEventsSubjects) {
				log.Printf("nats_consumer: using existing stream %q (covers %q)", name, runEventsSubjects)
				attached = true
				break
			}
		}
		if !attached {
			// 3. Create the stream bound to the wildcard subject.
			_, err = js.AddStream(&nats.StreamConfig{
				Name:     runEventsStream,
				Subjects: []string{runEventsSubjects},
				Storage:  nats.FileStorage,
			})
			if err != nil {
				return nil, fmt.Errorf("add stream: %w", err)
			}
			log.Printf("nats_consumer: created JetStream stream %q subjects=%q", runEventsStream, runEventsSubjects)
		}
	}
	// 4. Durable consumer. The server persists the per-subject
	//    sequence; on restart the next Fetch resumes from where the
	//    last successful ack stopped — that's the T2 guarantee.
	// No explicit PullMaxWaiting: the server default (512 outstanding fetch
	// requests) is used for a NEW consumer, and because no value is requested,
	// binding to an EXISTING consumer can never fail the config check.
	// Requesting a different MaxWaiting than the live consumer holds makes
	// nats.go refuse to bind, and the consumer then silently degrades to
	// ephemeral core NATS.
	sub, err := js.PullSubscribe(runEventsSubjects, runEventsConsumer)
	if err != nil {
		sub, err = js.Subscribe(runEventsSubjects, func(msg *nats.Msg) {
			c.publishToHub(msg.Data)
			_ = msg.Ack()
		}, nats.Durable(runEventsConsumer), nats.ManualAck())
		if err != nil {
			return nil, fmt.Errorf("durable subscribe: %w", err)
		}
	}
	log.Printf("nats_consumer: durable consumer %q ready (stream=%q)", runEventsConsumer, runEventsStream)
	return sub, nil
}

// subjectsMatch returns true if the configured stream subjects cover
// the required subject. Wildcards ('>') are not unwound; a stream
// configured with the same wildcard as the consumer is sufficient.
func subjectsMatch(configured []string, required string) bool {
	for _, s := range configured {
		if s == required || s == ">" || s == "*" {
			return true
		}
	}
	return false
}

func (c *NatsConsumer) run(nc *nats.Conn) {
	defer nc.Close()

	if sub, err := c.tryJetStream(nc); err == nil && sub != nil {
		c.consumeJetStream(sub)
		return
	} else if err != nil {
		// JetStream unavailable (server not configured for it, or the
		// wildcard consumer exists with incompatible params). Loudly
		// log the fallback so operators see it in production.
		log.Printf("nats_consumer: JetStream path unavailable (%v) — falling back to ephemeral core NATS. T2 (gateway-restart replay) is NOT durable in this mode.", err)
	}
	// Fallback: ephemeral core NATS. Same handler; no replay on restart.
	c.consumeCore(nc)
}

// consumeJetStream processes messages from the durable consumer and
// acks each. Fetching from a (subject, seq) cursor — that's the F2
// replay contract.
func (c *NatsConsumer) consumeJetStream(sub *nats.Subscription) {
	for {
		select {
		case <-c.ctx.Done():
			// Do NOT unsubscribe a DURABLE consumer on shutdown. Unsubscribe on a
			// durable consumer DELETES it, dropping the server-side ack cursor -
			// the next gateway would recreate it and replay from the start, which
			// breaks T2 resume-after-restart. Leaving it (and just closing this
			// NATS connection via run()'s defer) keeps the cursor server-side so a
			// restart resumes from the last ack.
			return
		default:
		}
		msgs, err := sub.Fetch(50)
		if err != nil {
			if errors.Is(err, nats.ErrTimeout) {
				continue
			}
			// Do NOT exit the consume loop on transient fetch errors
			// (e.g. Exceeded MaxWaiting) — log and keep consuming so
			// in-flight run events still reach the SSE hub.
			log.Printf("nats_consumer: fetch: %v (retrying)", err)
			continue
		}
		for _, msg := range msgs {
			c.publishToHub(msg.Data)
			// AckSync, not Ack: an async Ack is not confirmed to the server before
			// the connection closes, so a graceful gateway restart right after
			// delivering an event would LOSE the ack and the durable consumer would
			// redeliver from before it - breaking T2 resume-on-restart. AckSync
			// round-trips to confirm each ack; slower per message, but durability
			// is the whole point of the JetStream path.
			_ = msg.AckSync()
		}
	}
}

func (c *NatsConsumer) consumeCore(nc *nats.Conn) {
	sub, err := nc.Subscribe(runEventsSubjects, func(msg *nats.Msg) {
		c.publishToHub(msg.Data)
	})
	if err != nil {
		log.Printf("nats_consumer: subscribe: %v", err)
		return
	}
	<-c.ctx.Done()
	_ = sub.Unsubscribe()
}
