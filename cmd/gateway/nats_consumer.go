// Package gateway: NATS subscription consumer that fans events to the SSE Hub.
package gateway

import (
	"context"
	"encoding/json"
	"fmt"
	"log"

	"github.com/aegis/aegis/internal/stream"
	"github.com/nats-io/nats.go"
)

// NatsConsumer wraps a NATS wildcard subscription that pushes events into
// the Hub. A future task may swap the underlying transport for a JetStream
// consumer; this type is intentionally minimal until then.
type NatsConsumer struct {
	ctx    context.Context
	cancel context.CancelFunc
	hub    *stream.Hub
}

// StartNatsConsumer connects to NATS at url and starts consuming
// `aegis.v1.*.run.>` into the given Hub.
func StartNatsConsumer(url string, hub *stream.Hub) (*NatsConsumer, error) {
	nc, err := nats.Connect(url)
	if err != nil {
		return nil, fmt.Errorf("nats connect: %w", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	c := &NatsConsumer{ctx: ctx, cancel: cancel, hub: hub}
	go c.run(nc)
	return c, nil
}

func (c *NatsConsumer) Close() {
	c.cancel()
}

// run subscribes once per process to all run subjects and dispatches
// messages to the per-run Hub.
func (c *NatsConsumer) run(nc *nats.Conn) {
	defer nc.Close()
	// Subscribe to all `aegis.v1.*.run.>` subjects via wildcard.
	sub, err := nc.Subscribe("aegis.v1.*.run.>", func(msg *nats.Msg) {
		var ev struct {
			RunID string `json:"run_id"`
			Seq   int64  `json:"seq"`
			Type  string `json:"type"`
		}
		if err := json.Unmarshal(msg.Data, &ev); err != nil {
			log.Printf("nats_consumer: bad payload: %v", err)
			return
		}
		if ev.RunID == "" {
			return
		}
		c.hub.Publish(stream.Event{
			RunID: ev.RunID,
			Seq:   int(ev.Seq),
			Type:  ev.Type,
			Data:  msg.Data,
		})
	})
	if err != nil {
		log.Printf("nats_consumer: subscribe: %v", err)
		return
	}
	<-c.ctx.Done()
	_ = sub.Unsubscribe()
}
