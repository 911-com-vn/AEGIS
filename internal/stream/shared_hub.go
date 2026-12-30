package stream

import (
	"context"
	"log"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
)

const (
	// maxUnsaved bounds the events kept for Redis while it is away.
	maxUnsaved = 10_000
	redisRetry = time.Second
)

// readEvery is how soon an event is seen that another gateway stored and this
// one did not get itself. Tests change it.
var readEvery = time.Second

// shared is what a Hub needs to keep its events in Redis, so that a client can
// go on through any gateway. While Redis is away the hub works from memory, as
// one without Redis does, and stores later what it could not store.
type shared struct {
	log    *redisLog
	ctx    context.Context
	cancel context.CancelFunc

	mu      sync.Mutex // guards the fields below; taken before Hub.mu and runBus.mu
	unsaved unsavedQueue
	dropped int
	down    atomic.Bool // written with mu held
}

type unsaved struct {
	ev    Event
	floor int
}

// unsavedQueue is a bounded FIFO ring buffer of events waiting for Redis.
// Unlike slice reslicing (s = s[1:]), popping or dropping overwrites the
// slot with the zero value so Event.Data is immediately eligible for GC, and
// pushing back on retry (pushFront) is O(1) with zero allocations.
type unsavedQueue struct {
	buf  []unsaved
	head int
	n    int
}

func (q *unsavedQueue) pushBack(item unsaved) (dropped bool) {
	if len(q.buf) == 0 {
		q.buf = make([]unsaved, maxUnsaved)
	}
	if q.n == len(q.buf) {
		q.buf[q.head] = item
		q.head = (q.head + 1) % len(q.buf)
		return true
	}
	tail := (q.head + q.n) % len(q.buf)
	q.buf[tail] = item
	q.n++
	return false
}

func (q *unsavedQueue) popFront() (unsaved, bool) {
	if q.n == 0 {
		return unsaved{}, false
	}
	item := q.buf[q.head]
	q.buf[q.head] = unsaved{}
	q.head = (q.head + 1) % len(q.buf)
	q.n--
	return item, true
}

func (q *unsavedQueue) pushFront(item unsaved) (dropped bool) {
	if len(q.buf) == 0 {
		q.buf = make([]unsaved, maxUnsaved)
	}
	if q.n == len(q.buf) {
		q.buf[q.head] = item
		return true
	}
	q.head = (q.head - 1 + len(q.buf)) % len(q.buf)
	q.buf[q.head] = item
	q.n++
	return false
}

func (q *unsavedQueue) reset() {
	clear(q.buf)
	q.head = 0
	q.n = 0
	q.buf = nil
}

// NewSharedHub creates a hub that keeps run events in the Redis at addr
// ("host:port" or a redis:// URL). It does not need Redis to be up.
func NewSharedHub(addr string) (*Hub, error) {
	h := NewHub()
	l, err := newRedisLog(addr, h.ringCap)
	if err != nil {
		return nil, err
	}
	s := &shared{log: l}
	s.ctx, s.cancel = context.WithCancel(context.Background())
	h.shared = s
	return h, nil
}

// Shared reports whether the hub keeps its events in Redis.
func (h *Hub) Shared() bool { return h.shared != nil }

// Shutdown stops the use of Redis.
func (h *Hub) Shutdown() {
	if h.shared != nil {
		h.shared.cancel()
		_ = h.shared.log.rdb.Close()
	}
}

// StoredUpTo returns how far the NATS stream source has been stored by any
// gateway, 0 if that is not known.
func (h *Hub) StoredUpTo(source string) uint64 {
	ctx, cancel := context.WithTimeout(h.shared.ctx, 3*redisTimeout)
	defer cancel()
	seq, err := h.shared.log.position(ctx, source)
	if err != nil {
		h.redisFailed(err)
	}
	return seq
}

func (h *Hub) publishShared(ev Event) {
	s := h.shared
	if !s.down.Load() {
		index, err := s.log.append(s.ctx, ev, h.lastWatched(ev.RunID))
		if err == nil {
			h.stored(ev, index)
			return
		}
		if s.ctx.Err() != nil {
			return
		}
		h.redisFailed(err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	index := h.deliverLocal(ev)
	if index == 0 {
		return // it came back from Redis before
	}
	if s.unsaved.pushBack(unsaved{ev, index - 1}) {
		s.dropped++
	}
	if !s.down.Load() {
		h.setDown() // it came back in the meantime; the event is still to be stored
	}
}

// redisFailed logs the first failure and starts to wait for Redis.
func (h *Hub) redisFailed(err error) {
	s := h.shared
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ctx.Err() != nil || s.down.Load() {
		return
	}
	log.Printf("stream: run events are not shared between gateways, Redis fails: %v", err)
	h.setDown()
}

// setDown needs shared.mu.
func (h *Hub) setDown() {
	h.shared.down.Store(true)
	go h.storeUnsaved()
}

// storeUnsaved ends once Redis has everything it missed.
func (h *Hub) storeUnsaved() {
	s := h.shared
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-time.After(redisRetry):
		}
		err := s.log.rdb.Ping(s.ctx).Err()
		for err == nil {
			s.mu.Lock()
			next, ok := s.unsaved.popFront()
			if !ok {
				s.down.Store(false)
				log.Printf("stream: Redis is back, run events are shared again (%d lost)", s.dropped)
				s.unsaved.reset()
				s.dropped = 0
				s.mu.Unlock()
				return
			}
			s.mu.Unlock()
			if _, err = s.log.append(s.ctx, next.ev, next.floor); err != nil {
				s.mu.Lock()
				if s.unsaved.pushFront(next) {
					s.dropped++
				}
				s.mu.Unlock()
			}
		}
	}
}

// lastWatched is the newest index that clients of this gateway have seen. Should
// Redis lose its data, the index still grows.
func (h *Hub) lastWatched(runID string) int {
	h.mu.Lock()
	b := h.runs[runID]
	h.mu.Unlock()
	if b == nil {
		return 0
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.last
}

// stored tells the run's reader that there is something to read.
func (h *Hub) stored(ev Event, index int) {
	h.mu.Lock()
	b := h.runs[ev.RunID]
	h.mu.Unlock()
	if b == nil || index == 0 {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.subs) == 0 || index <= b.last {
		return
	}
	ev.Seq = index
	if b.cap > 0 && len(b.unread) >= b.cap {
		copy(b.unread, b.unread[1:])
		b.unread[len(b.unread)-1] = ev
	} else {
		b.unread = append(b.unread, ev)
	}
	select {
	case b.wake <- struct{}{}:
	default:
	}
}

// deliverLocal gives ev to the clients of this gateway only and returns the index
// it got, 0 if they had it already.
func (h *Hub) deliverLocal(ev Event) int {
	b := h.lockBus(ev.RunID)
	defer b.mu.Unlock()
	if ev.ID != "" {
		for i := range b.buf {
			if b.buf[i].ID == ev.ID {
				return 0
			}
		}
	}
	b.replayRing()
	for _, e := range b.unread {
		if e.Seq > b.last {
			b.emit(e)
		}
	}
	b.unread = nil
	ev.Seq = max(b.last+1, ev.Seq)
	b.emit(ev)
	if ev.ID != "" {
		if b.local == nil || len(b.local) >= b.cap {
			b.local = map[string]bool{}
		}
		b.local[ev.ID] = true
	}
	return ev.Seq
}

// lockBus returns the run's bus, locked and in use.
func (h *Hub) lockBus(runID string) *runBus {
	for {
		b := h.getOrCreate(runID)
		b.mu.Lock()
		if !b.closed {
			return b
		}
		b.mu.Unlock()
		h.forget(runID, b)
	}
}

func (h *Hub) forget(runID string, b *runBus) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.runs[runID] == b {
		delete(h.runs, runID)
	}
}

func (h *Hub) subscribeShared(runID string, s *subscription) func() {
	b := h.lockBus(runID)
	defer b.mu.Unlock()
	id := b.nextSub
	b.nextSub++
	b.subs[id] = s
	if b.stopRead == nil {
		b.loaded = false
		ctx, cancel := context.WithCancel(h.shared.ctx)
		b.stopRead = cancel
		go h.follow(ctx, runID, b)
		if h.shared.down.Load() {
			b.replayRing()
		}
	} else if b.loaded {
		b.replayTo(s)
	}
	return func() {
		b.mu.Lock()
		delete(b.subs, id)
		s.close()
		idle := len(b.subs) == 0 && b.stopRead != nil
		if idle {
			b.stopRead()
			b.stopRead = nil
			// What is in memory only is kept for whoever comes back.
			if idle = !h.shared.down.Load(); idle {
				b.closed = true
				if b.closeTimer != nil {
					b.closeTimer.Stop()
				}
			}
		}
		b.mu.Unlock()
		if idle {
			h.forget(runID, b)
		}
	}
}

// follow is the one reader of a run on this gateway. It ends with the run's last
// client.
func (h *Hub) follow(ctx context.Context, runID string, b *runBus) {
	tick := time.NewTicker(readEvery)
	defer tick.Stop()
	for {
		if !h.shared.down.Load() {
			b.mu.Lock()
			after := b.last
			if !b.loaded {
				after = 0
			}
			b.mu.Unlock()
			events, err := h.shared.log.read(ctx, runID, after)
			if ctx.Err() != nil {
				return
			}
			if err != nil {
				h.redisFailed(err)
			} else {
				b.take(ctx, events)
				if n := len(events); n > 0 && events[n-1].End {
					h.ScheduleClose(runID, DefaultTerminalRetain)
				}
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-b.wake:
		case <-tick.C:
		}
	}
}

// take hands on what was read from Redis.
func (b *runBus) take(ctx context.Context, events []Event) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if ctx.Err() != nil {
		return
	}
	if !b.loaded {
		// The clients so far have got nothing yet. The ring can hold events from
		// a time without Redis.
		have := make(map[string]bool, len(events))
		for _, e := range events {
			have[e.ID] = true
		}
		merged := events
		for _, e := range b.ring() {
			if (len(events) == 0 || e.Seq > events[len(events)-1].Seq) && (e.ID == "" || !have[e.ID]) {
				merged = append(merged, e)
			}
		}
		b.buf, b.head = nil, 0
		for _, e := range merged {
			b.record(e)
			b.last = max(b.last, e.Seq)
		}
		b.replayRing()
	} else {
		for _, e := range events {
			switch {
			case e.Seq <= b.last:
			case b.local[e.ID]:
				b.last = e.Seq
			default:
				b.emit(e)
			}
		}
	}
	rest := b.unread[:0]
	for _, e := range b.unread {
		if e.Seq > b.last {
			rest = append(rest, e)
		}
	}
	b.unread = rest
}

// The methods below need b.mu.

func (b *runBus) emit(ev Event) {
	b.record(ev)
	b.last = ev.Seq
	for _, s := range b.subs {
		s.enqueue(ev)
	}
}

func (b *runBus) ring() []Event {
	out := make([]Event, 0, len(b.buf))
	for i := range b.buf {
		out = append(out, b.buf[(b.head+i)%len(b.buf)])
	}
	return out
}

func (b *runBus) replayTo(s *subscription) {
	from := s.lastSeq
	for _, e := range b.ring() {
		if e.Seq > from {
			s.enqueue(e)
		}
	}
}

// replayRing starts the clients that waited for the run to be read from Redis.
func (b *runBus) replayRing() {
	if b.loaded {
		return
	}
	b.loaded = true
	for _, s := range b.subs {
		b.replayTo(s)
	}
}

// localID names an event the gateway made itself.
func localID(typ string) string {
	return "gw_" + typ + "_" + strconv.FormatInt(time.Now().UnixNano(), 36)
}
