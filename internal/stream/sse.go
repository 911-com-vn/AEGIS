// Package stream implements Server-Sent Events (SSE) fan-out for run event
// streams: a per-run ring buffer for Last-Event-ID resume and a collapse
// marker for slow consumers (spec §8.2, §8.3).
package stream

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/aegis/aegis/internal/redact"
)

// EventTypeCollapsed is the event type emitted to a subscriber whose buffer
// overflowed. Its `id` is the seq of the newest event that was dropped, so a
// client can resume (or refetch the transcript) from there.
const EventTypeCollapsed = "run.output.collapsed"

// Tunables. Ring capacity follows spec §8.3 (retain the most recent 2000
// events per run for resume).
const (
	// DefaultRingCapacity is how many events are retained per run for resume.
	DefaultRingCapacity = 2000
	// DefaultSubBuffer is the per-subscriber channel depth.
	DefaultSubBuffer = 256
	// DefaultHeartbeat is how often a `: heartbeat` comment is written to an
	// otherwise idle stream so proxies keep the connection open.
	DefaultHeartbeat = 15 * time.Second
	// DefaultDrainTimeout applies only to requests that cannot signal a client
	// disconnect (see ServeSSE): the stream ends after this much silence.
	DefaultDrainTimeout = 30 * time.Second
	// DefaultTerminalRetain keeps a finished run's ring buffer briefly for
	// Last-Event-ID resume before Hub.ScheduleClose drops it from memory.
	DefaultTerminalRetain = 60 * time.Second
)

// Event is a single SSE event for one run.
type Event struct {
	RunID string `json:"run_id"`
	Seq   int    `json:"seq"`
	Type  string `json:"type"` // e.g. "run.output.delta"
	Data  []byte `json:"-"`    // raw JSON payload (SSE data field)

	// ID is the event_id; an event that comes twice is shown once. Only a shared
	// hub uses this and the fields below.
	ID string `json:"-"`
	// Source and SourceSeq say where in which NATS stream the event was.
	Source    string `json:"-"`
	SourceSeq uint64 `json:"-"`
	// End marks the last event of a run.
	End bool `json:"-"`
}

// Hub fans out events to per-run subscribers and retains a recent tail of each
// run's events so reconnecting clients can resume from a Last-Event-ID.
type Hub struct {
	mu      sync.Mutex
	ringCap int
	runs    map[string]*runBus
	shared  *shared // nil: events are kept in memory only
}

// NewHub creates an event hub with the default ring capacity.
func NewHub() *Hub { return NewHubWithCapacity(DefaultRingCapacity) }

// NewHubWithCapacity creates an event hub retaining ringCap events per run.
func NewHubWithCapacity(ringCap int) *Hub {
	if ringCap <= 0 {
		ringCap = DefaultRingCapacity
	}
	return &Hub{ringCap: ringCap, runs: map[string]*runBus{}}
}

// runBus holds the retained events and live subscribers of a single run.
//
// mu guards every field and is held across fan-out. That is safe because all
// sends to subscriber channels are non-blocking (see subscription.enqueue), and
// it gives subscribers a single, consistent ordering: an event is either in the
// ring when a subscriber registers (and thus replayed) or fanned out to it
// afterwards — never both, never out of order.
type runBus struct {
	mu         sync.Mutex
	buf        []Event // ring of the most recent events, oldest at head
	head       int
	cap        int
	subs       map[uint64]*subscription
	nextSub    uint64
	closed     bool
	closeTimer *time.Timer

	// Only a shared hub (shared_hub.go) uses the fields below.
	last     int                // index of the newest event delivered
	loaded   bool               // buf holds what Redis had, or Redis is away
	unread   []Event            // stored by this gateway, not yet read back
	local    map[string]bool    // event IDs delivered without Redis
	wake     chan struct{}      // something was stored
	stopRead context.CancelFunc // non-nil while the run is read
}

// subscription is one consumer's queue.
type subscription struct {
	ch chan Event
	// once guards close(ch) so cancel + Hub.Close cannot double-close.
	once sync.Once
	// The fields below are only touched while the owning runBus lock is held.
	lastSeq       int
	collapsed     int
	lastWasMarker bool
}

// getOrCreate returns the bus for a run, creating it if missing.
func (h *Hub) getOrCreate(runID string) *runBus {
	h.mu.Lock()
	defer h.mu.Unlock()
	b, ok := h.runs[runID]
	if !ok {
		b = &runBus{
			cap:  h.ringCap,
			subs: map[uint64]*subscription{},
			wake: make(chan struct{}, 1),
		}
		h.runs[runID] = b
	}
	return b
}

// Publish retains an event in the run's ring buffer and fans it out to every
// live subscriber. It never blocks on a slow subscriber.
func (h *Hub) Publish(ev Event) {
	if h.shared != nil {
		h.publishShared(ev)
		return
	}
	b := h.getOrCreate(ev.RunID)
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return
	}
	b.record(ev)
	for _, s := range b.subs {
		s.enqueue(ev)
	}
}

// PublishLocal publishes an event the gateway made itself. It takes the seq of
// the run's newest event, so a client that resumes from it misses nothing.
func (h *Hub) PublishLocal(runID, typ string, data []byte) {
	if h.shared != nil {
		h.publishShared(Event{RunID: runID, Type: typ, Data: data, ID: localID(typ)})
		return
	}
	b := h.getOrCreate(runID)
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return
	}
	ev := Event{RunID: runID, Type: typ, Data: data}
	if n := len(b.buf); n > 0 {
		ev.Seq = b.buf[(b.head+n-1)%n].Seq
	}
	b.record(ev)
	for _, s := range b.subs {
		s.enqueue(ev)
	}
}

// record appends ev to the ring, evicting the oldest event when full.
// Caller must hold b.mu.
func (b *runBus) record(ev Event) {
	if len(b.buf) < b.cap {
		b.buf = append(b.buf, ev)
		return
	}
	b.buf[b.head] = ev
	b.head = (b.head + 1) % b.cap
}

// Subscribe returns a channel of events for runID plus a cancel func that must
// be called to release the subscription.
//
// fromLastEventID is the client's `Last-Event-ID` (an event seq as decimal
// text); retained events with a greater seq are replayed before live events.
// An empty or unparsable value means "from the beginning of what is retained".
// subBuffer sets the channel depth; <= 0 selects DefaultSubBuffer.
func (h *Hub) Subscribe(runID, fromLastEventID string, subBuffer int) (<-chan Event, func()) {
	if subBuffer <= 0 {
		subBuffer = DefaultSubBuffer
	}
	fromSeq := parseLastEventID(fromLastEventID)
	s := &subscription{ch: make(chan Event, subBuffer), lastSeq: fromSeq}

	if h.shared != nil {
		return s.ch, h.subscribeShared(runID, s)
	}

	b := h.getOrCreate(runID)
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		s.close()
		return s.ch, func() {}
	}
	id := b.nextSub
	b.nextSub++
	b.subs[id] = s
	// Replay the retained tail while still holding the lock, so no concurrent
	// Publish can interleave ahead of the replay.
	for i := 0; i < len(b.buf); i++ {
		if e := b.buf[(b.head+i)%len(b.buf)]; e.Seq > fromSeq {
			s.enqueue(e)
		}
	}
	b.mu.Unlock()

	cancel := func() {
		b.mu.Lock()
		delete(b.subs, id)
		s.close()
		b.mu.Unlock()
	}
	return s.ch, cancel
}

// Retained returns the events still held for a run, oldest first.
func (h *Hub) Retained(runID string) []Event {
	if h.shared != nil && !h.shared.down.Load() {
		events, err := h.shared.log.read(h.shared.ctx, runID, 0)
		if err == nil {
			return events
		}
		h.redisFailed(err)
	}
	h.mu.Lock()
	b := h.runs[runID]
	h.mu.Unlock()
	if b == nil {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]Event, 0, len(b.buf))
	for i := range b.buf {
		out = append(out, b.buf[(b.head+i)%len(b.buf)])
	}
	return out
}

// Close ends every stream for a run and drops its retained events. Publishing
// to a closed run is a no-op.
func (h *Hub) Close(runID string) {
	h.mu.Lock()
	b, ok := h.runs[runID]
	delete(h.runs, runID)
	h.mu.Unlock()
	if !ok {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closeTimer != nil {
		b.closeTimer.Stop()
		b.closeTimer = nil
	}
	b.closed = true
	b.buf = nil
	if b.stopRead != nil {
		b.stopRead()
		b.stopRead = nil
	}
	for id, s := range b.subs {
		s.close()
		delete(b.subs, id)
	}
}

// ScheduleClose closes runID after delay so reconnecting SSE clients have a
// brief Last-Event-ID resume window while preventing unbounded memory growth
// in Hub.runs after runs reach a terminal state. If delay <= 0, Close runs
// immediately.
func (h *Hub) ScheduleClose(runID string, delay time.Duration) {
	if delay <= 0 {
		h.Close(runID)
		return
	}
	h.mu.Lock()
	b, ok := h.runs[runID]
	h.mu.Unlock()
	if !ok {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed || b.closeTimer != nil {
		return
	}
	b.closeTimer = time.AfterFunc(delay, func() {
		h.Close(runID)
	})
}

// ActiveRuns returns the number of runs currently retained in memory.
func (h *Hub) ActiveRuns() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.runs)
}

// enqueue delivers ev to the subscriber without ever blocking.
//
// When the channel is full the consumer is too slow to keep up, so the oldest
// queued event is discarded to make room and a EventTypeCollapsed marker is
// queued in its place, telling the client how many events it missed and up to
// which seq. Markers and real events alternate on repeated overflow, so a
// flooded client still receives the newest events instead of markers only.
//
// Caller must hold the owning runBus lock.
func (s *subscription) enqueue(ev Event) {
	select {
	case s.ch <- ev:
		s.lastSeq = ev.Seq
		s.lastWasMarker = false
		return
	default:
	}

	// Full: evict the oldest queued event.
	select {
	case old := <-s.ch:
		if old.Type != EventTypeCollapsed {
			s.collapsed++
		}
	default:
	}

	if s.lastWasMarker {
		// The client already has an unread marker; deliver the newest event.
		select {
		case s.ch <- ev:
			s.lastSeq = ev.Seq
			s.lastWasMarker = false
		default:
			s.collapsed++
		}
		return
	}

	s.collapsed++ // ev itself is represented by the marker, not delivered
	marker := Event{
		RunID: ev.RunID,
		Seq:   ev.Seq,
		Type:  EventTypeCollapsed,
		Data:  collapsePayload(s.collapsed, ev.Seq),
	}
	select {
	case s.ch <- marker:
		s.lastSeq = ev.Seq
		s.lastWasMarker = true
	default:
	}
}

func (s *subscription) close() { s.once.Do(func() { close(s.ch) }) }

func collapsePayload(collapsed, throughSeq int) []byte {
	payload := struct {
		Collapsed  int `json:"collapsed"`
		ThroughSeq int `json:"through_seq"`
	}{Collapsed: collapsed, ThroughSeq: throughSeq}
	b, err := json.Marshal(payload)
	if err != nil {
		return []byte(`{"collapsed":0,"through_seq":0}`)
	}
	return b
}

// parseLastEventID converts a Last-Event-ID value to a seq; 0 on any problem.
func parseLastEventID(v string) int {
	if v == "" {
		return 0
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 0 {
		return 0
	}
	return n
}

// Handler serves a run's events over HTTP as an SSE stream.
type Handler struct {
	hub *Hub

	// SubBuffer is the per-connection channel depth.
	SubBuffer int
	// Heartbeat is the idle-comment interval; <= 0 disables heartbeats.
	Heartbeat time.Duration
	// DrainTimeout ends a stream whose request cannot report a client
	// disconnect (see ServeSSE) after this much silence.
	DrainTimeout time.Duration
	// ModeratorFactory enables optional lock-free consumer-owned streaming
	// output moderation (DF-16 / R41). When nil and AEGIS_STREAM_MODERATION=1,
	// NewStreamModerator(0, nil) is created per stream goroutine.
	ModeratorFactory func() *redact.StreamModerator
}

// NewHandler creates an SSE handler with default tunables.
func NewHandler(h *Hub) *Handler {
	return &Handler{
		hub:          h,
		SubBuffer:    DefaultSubBuffer,
		Heartbeat:    DefaultHeartbeat,
		DrainTimeout: DefaultDrainTimeout,
	}
}

// NewHandlerWithTimeout creates an SSE handler with the default tunables and
// a caller-specified drain timeout. It is useful for synthetic HTTP requests
// whose context cannot signal disconnects, especially in tests.
func NewHandlerWithTimeout(h *Hub, timeout time.Duration) *Handler {
	handler := NewHandler(h)
	handler.DrainTimeout = timeout
	return handler
}

// run is closed, or a write fails. lastEventID resumes from a previous
// connection; when empty the request's `Last-Event-ID` header is used.
//
// A request whose context can never be canceled (Context().Done() == nil, e.g.
// a synthetic httptest request) gives no client-disconnect signal, so such a
// stream ends once it has been idle for DrainTimeout instead of hanging.
func (h *Handler) ServeSSE(w http.ResponseWriter, r *http.Request, runID, lastEventID string) error {
	if lastEventID == "" {
		lastEventID = r.Header.Get("Last-Event-ID")
	}

	header := w.Header()
	header.Set("Content-Type", "text/event-stream")
	header.Set("Cache-Control", "no-cache")
	header.Set("Connection", "keep-alive")
	header.Set("X-Accel-Buffering", "no") // disable proxy buffering
	w.WriteHeader(http.StatusOK)

	flush := func() {}
	if f, ok := w.(http.Flusher); ok {
		flush = f.Flush
	}
	flush()

	sub, cancel := h.hub.Subscribe(runID, lastEventID, h.SubBuffer)
	defer cancel()

	var (
		moderator    *redact.StreamModerator
		rawBuffered  strings.Builder
		emittedText  strings.Builder
		lastDeltaEv  Event
		hasDeltaEv   bool
		modFailed    bool
		modFinalized bool
	)
	if h.ModeratorFactory != nil {
		moderator = h.ModeratorFactory()
	} else if os.Getenv("AEGIS_STREAM_MODERATION") == "1" {
		moderator = redact.NewStreamModerator(0, nil)
	}

	writeModeratedDelta := func(baseEv Event, baseObj map[string]any, fullOrApproved string, isFullCandidate bool) error {
		prev := emittedText.String()
		evOut := baseEv
		obj := make(map[string]any, len(baseObj)+1)
		for k, v := range baseObj {
			obj[k] = v
		}
		if isFullCandidate {
			if moderator.DirectOutput() {
				if prev != "" {
					obj["replace"] = true
				}
				obj["delta"] = fullOrApproved
				emittedText.Reset()
				emittedText.WriteString(fullOrApproved)
			} else if strings.HasPrefix(fullOrApproved, prev) {
				slice := fullOrApproved[len(prev):]
				if slice == "" {
					return nil
				}
				obj["delta"] = slice
				emittedText.WriteString(slice)
			} else {
				if prev != "" {
					obj["replace"] = true
				}
				obj["delta"] = fullOrApproved
				emittedText.Reset()
				emittedText.WriteString(fullOrApproved)
			}
		} else {
			if fullOrApproved == "" {
				return nil
			}
			obj["delta"] = fullOrApproved
			emittedText.WriteString(fullOrApproved)
		}
		patched, err := json.Marshal(obj)
		if err != nil {
			return err
		}
		evOut.Data = patched
		if err := writeEvent(w, evOut); err != nil {
			return err
		}
		flush()
		return nil
	}

	flushModeratedTail := func() error {
		if moderator == nil || modFinalized || modFailed || !hasDeltaEv || moderator.DirectOutput() {
			return nil
		}
		modFinalized = true
		ans, _, err := moderator.Finalize(rawBuffered.String())
		if err != nil {
			modFailed = true
			return nil
		}
		baseObj := map[string]any{}
		if len(lastDeltaEv.Data) > 0 {
			_ = json.Unmarshal(lastDeltaEv.Data, &baseObj)
		}
		return writeModeratedDelta(lastDeltaEv, baseObj, ans, true)
	}

	done := r.Context().Done()

	var drainC <-chan time.Time
	var drain *time.Timer
	drainTimeout := h.DrainTimeout
	if drainTimeout <= 0 {
		drainTimeout = DefaultDrainTimeout
	}
	if done == nil {
		drain = time.NewTimer(drainTimeout)
		defer drain.Stop()
		drainC = drain.C
	}

	var heartbeatC <-chan time.Time
	if h.Heartbeat > 0 {
		ticker := time.NewTicker(h.Heartbeat)
		defer ticker.Stop()
		heartbeatC = ticker.C
	}

	for {
		select {
		case <-done:
			return nil
		case <-drainC:
			return flushModeratedTail()
		case <-heartbeatC:
			if _, err := io.WriteString(w, ": heartbeat\n\n"); err != nil {
				return err
			}
			flush()
		case ev, ok := <-sub:
			if !ok {
				return flushModeratedTail()
			}
			if moderator != nil {
				if (ev.Type == "run.output.delta" || ev.Type == "output") && len(ev.Data) > 0 {
					var obj map[string]any
					if json.Unmarshal(ev.Data, &obj) == nil {
						if d, ok := obj["delta"].(string); ok && d != "" {
							if modFailed || moderator.DirectOutput() {
								// Fail closed / stop emitting further deltas after DirectOutput.
								continue
							}
							hasDeltaEv = true
							lastDeltaEv = ev
							rawBuffered.WriteString(d)
							approved, repl, mErr := moderator.Append(d)
							if mErr != nil {
								// Fail closed: never emit unmoderated raw delta on evaluator error.
								modFailed = true
								continue
							}
							if repl != nil {
								if err := writeModeratedDelta(ev, obj, *repl, true); err != nil {
									return err
								}
								if drain != nil {
									drain.Reset(drainTimeout)
								}
								continue
							}
							if approved != "" {
								if err := writeModeratedDelta(ev, obj, approved, false); err != nil {
									return err
								}
								if drain != nil {
									drain.Reset(drainTimeout)
								}
								continue
							}
							// Buffering (< BufferSize): hold back raw delta until checked or Finalize.
							if drain != nil {
								drain.Reset(drainTimeout)
							}
							continue
						}
					}
				} else if ev.End || strings.HasPrefix(ev.Type, "run.completed") || strings.HasPrefix(ev.Type, "run.failed") || strings.HasPrefix(ev.Type, "run.cancelled") {
					if err := flushModeratedTail(); err != nil {
						return err
					}
				}
			}
			if err := writeEvent(w, ev); err != nil {
				return err
			}
			flush()
			if drain != nil {
				drain.Reset(drainTimeout)
			}
		}
	}
}

// FromHTTPHandler adapts ServeSSE for one run to a net/http handler.
func (h *Handler) FromHTTPHandler(runID string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		_ = h.ServeSSE(w, r, runID, r.Header.Get("Last-Event-ID"))
	}
}

// writeEvent writes one SSE frame: `id:`, `event:` and one `data:` line per
// line of payload (a bare newline would otherwise terminate the frame).
func writeEvent(w io.Writer, ev Event) error {
	data := ev.Data
	if len(data) == 0 {
		encoded, err := json.Marshal(ev)
		if err != nil {
			encoded = []byte("{}")
		}
		data = encoded
	}
	var frame bytes.Buffer
	fmt.Fprintf(&frame, "id: %d\nevent: %s\n", ev.Seq, ev.Type)
	for _, line := range bytes.Split(data, []byte("\n")) {
		frame.WriteString("data: ")
		frame.Write(bytes.TrimSuffix(line, []byte("\r")))
		frame.WriteString("\n")
	}
	frame.WriteString("\n")
	_, err := w.Write(frame.Bytes())
	return err
}
