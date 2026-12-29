package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"strconv"
	"strings"
	"time"

	"github.com/aegis/aegis/internal/cluster"
	"github.com/aegis/aegis/internal/stream"
	"github.com/nats-io/nats.go"
)

// newRunHub returns a hub that shares run events with the other gateways, or one
// that keeps them in memory if no Redis is configured.
func newRunHub(redisAddr string) *stream.Hub {
	if redisAddr == "" {
		return stream.NewHub()
	}
	hub, err := stream.NewSharedHub(redisAddr)
	if err != nil {
		log.Printf("aegis-gateway: %v (clients can resume a run only through the same gateway)", err)
		return stream.NewHub()
	}
	return hub
}

// startFeed gives a shared hub every run event, in order.
//
// The durable consumer cannot: all gateways share it, so each gets some of the
// events, and those that a dying gateway held come again later, out of order. It
// stays the one that records status and cost, which must happen once. Every
// gateway stores all events in the same order, and Redis keeps the first copy.
//
// If the feed cannot start, the durable consumer goes on publishing to the hub.
func (c *NatsConsumer) startFeed(nc *nats.Conn, durable *nats.Subscription) (stop func()) {
	if !c.hub.Shared() {
		return func() {}
	}
	f := &runFeed{c: c, fence: cluster.NewClosedRunWriteFence()}
	err := f.open(nc, durable)
	if err != nil {
		log.Printf("nats_consumer: WARNING cannot follow all run events (%v). With more than one gateway, watchers can get them out of order", err)
		return func() {}
	}
	ctx, cancel := context.WithCancel(c.handlerContext())
	done := make(chan struct{})
	c.feeding.Store(true)
	go func() {
		defer close(done)
		f.run(ctx)
	}()
	return func() {
		cancel()
		<-done
		c.feeding.Store(false)
	}
}

type runFeed struct {
	c      *NatsConsumer
	js     nats.JetStreamContext
	sub    *nats.Subscription
	stream string
	source string // names this stream; one that was made anew counts from 1 again
	next   uint64
	seen   recentIDs
	fence  *cluster.ClosedRunWriteFence
}

func (f *runFeed) open(nc *nats.Conn, durable *nats.Subscription) error {
	js, err := nc.JetStream()
	if err != nil {
		return err
	}
	info, err := durable.ConsumerInfo()
	if err != nil {
		return err
	}
	si, err := js.StreamInfo(info.Stream)
	if err != nil {
		return err
	}
	f.js, f.stream, f.source = js, info.Stream, strconv.FormatInt(si.Created.UnixNano(), 10)
	f.next = f.c.hub.StoredUpTo(f.source) + 1
	if f.next == 1 {
		// Nothing is known in Redis: go on where the status records are.
		f.next = info.AckFloor.Stream + 1
	}
	return f.subscribe()
}

func (f *runFeed) subscribe() (err error) {
	f.sub, err = f.js.SubscribeSync(runEventsSubjects, nats.OrderedConsumer(), nats.BindStream(f.stream), nats.StartSequence(f.next))
	return err
}

func (f *runFeed) run(ctx context.Context) {
	for failures := 0; ctx.Err() == nil; {
		msg, err := f.sub.NextMsgWithContext(ctx)
		if err == nil {
			failures = 0
			f.handle(msg)
			continue
		}
		if ctx.Err() != nil {
			break
		}
		if failures++; failures%30 == 1 {
			log.Printf("nats_consumer: the feed of run events stopped, starting it again: %v", err)
		}
		_ = f.sub.Unsubscribe()
		select {
		case <-ctx.Done():
		case <-time.After(time.Second):
			if err := f.subscribe(); err != nil && !errors.Is(err, nats.ErrTimeout) && failures%30 == 1 {
				log.Printf("nats_consumer: the feed of run events: %v", err)
			}
		}
	}
	_ = f.sub.Unsubscribe()
}

func (f *runFeed) handle(msg *nats.Msg) {
	var at uint64
	if meta, err := msg.Metadata(); err == nil {
		at = meta.Sequence.Stream
		f.next = at + 1
	}
	var ev wireRunEvent
	if strings.HasSuffix(msg.Subject, ".run.cancel") || json.Unmarshal(msg.Data, &ev) != nil {
		return
	}
	// Without a type it is a dispatch, which holds credentials, or a question.
	if ev.Type == "" || ev.RunID == "" || !f.seen.add(ev.EventID) || !f.fence.AllowWrite(ev.RunID) {
		return
	}
	end := false
	switch ev.correctOutcome(normalizeRunEventType(ev.Type)) {
	case "completed", "finished", "failed", "cancelled", "orphaned":
		end = true
	}
	f.c.hub.Publish(stream.Event{
		RunID: ev.RunID, Seq: int(ev.Seq), Type: ev.Type, Data: msg.Data,
		ID: ev.EventID, Source: f.source, SourceSeq: at, End: end,
	})
	if end {
		f.fence.Close(ev.RunID)
		f.c.hub.ScheduleClose(ev.RunID, stream.DefaultTerminalRetain)
	}
}
