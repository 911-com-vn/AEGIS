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
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/aegis/aegis/internal/budget"
	"github.com/aegis/aegis/internal/cluster"
	"github.com/aegis/aegis/internal/metrics"
	"github.com/aegis/aegis/internal/natsconn"
	"github.com/aegis/aegis/internal/stream"
	"github.com/nats-io/nats.go"
)

const (
	runEventsStream   = "AEGIS_RUN_EVENTS"
	runEventsSubjects = "aegis.v1.*.run.>"
	runEventsConsumer = "gateway_run_consumer"

	// tapStdoutMaxBytes bounds the per-run stdout tail kept for the F16
	// output capture (design §5.3g). tapMaxBufferedRuns bounds the map so a
	// long-lived gateway cannot leak memory on abandoned runs.
	tapStdoutMaxBytes  = 256 << 10
	tapMaxBufferedRuns = 4096
)

// wireRunEvent is the run envelope emitted by the node daemon. The extra
// fields below are only read by the optional F16 tap; RunObserver/SSE keep
// consuming the same base fields.
type wireRunEvent struct {
	EventID    string  `json:"event_id"`
	RunID      string  `json:"run_id"`
	Seq        int64   `json:"seq"`
	Type       string  `json:"type"`
	TaskID     string  `json:"task_id"`
	CostUSD    float64 `json:"cost_usd"`
	DurationMS int64   `json:"duration_ms"`
	Engine     string  `json:"engine"`
	Model      string  `json:"model"`
	NodeID     string  `json:"node_id"`
	// PromptTokens is what the agent's final report says about its input.
	PromptTokens *struct {
		Uncached   float64 `json:"uncached"`
		CacheRead  float64 `json:"cache_read"`
		CacheWrite float64 `json:"cache_write"`
	} `json:"prompt_tokens"`
	OccurredAt time.Time `json:"occurred_at"`
	// WorkspaceID is needed to authorise GET /tasks/:id and to address the
	// run.cancel subject, so the record keeps it rather than guessing later.
	WorkspaceID string `json:"workspace_id"`
	ExitCode    int    `json:"exit_code"`
	Error       string `json:"error"`
	ResultText  string `json:"result_text"`
	Line        string `json:"line"`
	Text        string `json:"text"`
	Delta       string `json:"delta"`
	// Content and Messages stay raw: their shape varies by engine, and an
	// unexpected one must not get the whole event rejected.
	Content json.RawMessage `json:"content"`
	// Messages is how turn events (wrappers, hooks, Claude's final-result
	// fallback) carry the reply.
	Messages json.RawMessage `json:"messages"`
}

func (e wireRunEvent) contentText() string {
	var s string
	_ = json.Unmarshal(e.Content, &s)
	return s
}

// assistantText joins the agent's own words. Other roles are left out: a prompt
// quotes the decision format and must never be read as a decision.
func (e wireRunEvent) assistantText() string {
	var msgs []struct {
		Role    string `json:"role"`
		Content any    `json:"content"`
	}
	if json.Unmarshal(e.Messages, &msgs) != nil {
		return ""
	}
	var parts []string
	for _, m := range msgs {
		if s, ok := m.Content.(string); ok && m.Role == "assistant" && s != "" {
			parts = append(parts, s)
		}
	}
	return strings.Join(parts, "\n")
}

// extractClaudeStreamJSON unwraps Claude Code --output-format stream-json NDJSON
// lines before they enter the F16 tap stdout buffer. Without this, escaped `\n`
// inside JSON strings hides ```aegis-output / ```aegis-decision fences and
// system/thinking_tokens lines overflow the 256 KiB tail buffer. Non-Claude-JSON
// chunks return ("", false) so callers keep them verbatim.
func extractClaudeStreamJSON(chunk string) (string, bool) {
	trimmed := strings.TrimSpace(chunk)
	if !strings.HasPrefix(trimmed, "{") {
		return "", false
	}
	lines := strings.Split(trimmed, "\n")
	var out []string
	anyHandled := false
	for _, line := range lines {
		l := strings.TrimSpace(line)
		if l == "" {
			continue
		}
		if !strings.HasPrefix(l, "{") {
			out = append(out, line)
			continue
		}
		var frame struct {
			Type    string `json:"type"`
			Result  string `json:"result"`
			Message struct {
				Content []struct {
					Type string `json:"type"`
					Text string `json:"text"`
				} `json:"content"`
			} `json:"message"`
		}
		if json.Unmarshal([]byte(l), &frame) != nil {
			out = append(out, line)
			continue
		}
		switch frame.Type {
		case "system", "user", "stream_event":
			anyHandled = true
		case "assistant":
			anyHandled = true
			for _, block := range frame.Message.Content {
				if block.Type == "text" && block.Text != "" {
					out = append(out, block.Text)
				}
			}
		case "result":
			anyHandled = true
			if frame.Result != "" {
				out = append(out, frame.Result)
			}
		default:
			out = append(out, line)
		}
	}
	if !anyHandled {
		return "", false
	}
	return strings.Join(out, "\n"), true
}

// RunEvent is the normalized view of one run event consumed from NATS and
// handed to a RunEventListener. OutputText is the bounded stdout tail buffered
// for that run (plus any result_text on the terminal event).
type RunEvent struct {
	RunID       string
	TaskID      string
	WorkspaceID string
	Type        string
	Seq         int64
	Terminal    bool
	State       string // "completed" | "failed" | "cancelled" when Terminal is true
	OutputText  string
	ErrCode     string
	ErrMsg      string
	Data        []byte
}

// RunEventListener receives run events from a trusted NATS bus. It is
// registered with SetRunEventListener before StartNatsConsumer.
type RunEventListener func(ev RunEvent)

// PermissionRequestPayload is the ACP onPermission NATS request contract (§4.3).
type PermissionRequestPayload struct {
	RequestID    string           `json:"request_id"`
	RunID        string           `json:"run_id"`
	WorkspaceID  string           `json:"workspace_id"`
	NodeID       string           `json:"node_id"`
	PrincipalID  string           `json:"principal_id"`
	ToolTitle    string           `json:"tool_title"`
	ToolKind     string           `json:"tool_kind"`
	RiskClass    string           `json:"risk_class"`
	Question     map[string]any   `json:"question,omitempty"`
	Options      []map[string]any `json:"options,omitempty"`
	ReplySubject string           `json:"reply_subject"`
	TimeoutMS    int              `json:"timeout_ms,omitempty"`
}

// PermissionRequestHandler handles inbound ACP permission requests from nodes.
type PermissionRequestHandler func(ctx context.Context, req PermissionRequestPayload)

var (
	runEventListenerMu sync.RWMutex
	runEventListener   RunEventListener

	permHandlerMu             sync.RWMutex
	permHandler               PermissionRequestHandler
	runCancelledHandler       func(ctx context.Context, runID string)
	cancelledRunActiveHandler func(ctx context.Context, workspaceID, runID string)
)

// SetPermissionRequestHandler installs the handler for aegis.v1.*.run.*.permission.request.
func SetPermissionRequestHandler(fn PermissionRequestHandler) {
	permHandlerMu.Lock()
	permHandler = fn
	permHandlerMu.Unlock()
}

func currentPermissionRequestHandler() PermissionRequestHandler {
	permHandlerMu.RLock()
	defer permHandlerMu.RUnlock()
	return permHandler
}

// SetRunCancelledHandler installs a handler for runs that a node reports as
// cancelled, whoever asked for it. Call it before NewApp.
func SetRunCancelledHandler(fn func(ctx context.Context, runID string)) {
	permHandlerMu.Lock()
	runCancelledHandler = fn
	permHandlerMu.Unlock()
}

func currentRunCancelledHandler() func(ctx context.Context, runID string) {
	permHandlerMu.RLock()
	defer permHandlerMu.RUnlock()
	return runCancelledHandler
}

// SetCancelledRunActiveHandler installs a handler for runs that were cancelled
// but still report work. It is called for every such event. Call it before NewApp.
func SetCancelledRunActiveHandler(fn func(ctx context.Context, workspaceID, runID string)) {
	permHandlerMu.Lock()
	cancelledRunActiveHandler = fn
	permHandlerMu.Unlock()
}

func currentCancelledRunActiveHandler() func(ctx context.Context, workspaceID, runID string) {
	permHandlerMu.RLock()
	defer permHandlerMu.RUnlock()
	return cancelledRunActiveHandler
}

// SetRunEventListener installs a process-wide tap that STARTNatsConsumer feeds
// run events to. It must be called before StartNatsConsumer/gateway.NewApp.
// Pass nil to clear it. Events are only delivered when the NATS URL carries
// both TLS (tls://) and credentials; otherwise the tap is disabled loudly.
func SetRunEventListener(fn RunEventListener) {
	runEventListenerMu.Lock()
	runEventListener = fn
	runEventListenerMu.Unlock()
}

// runEventArchive is given every run event as it came from a node, to keep it.
// It must not block.
var runEventArchive func(runID, eventID, typ string, seq int64, data []byte)

// SetRunEventArchive installs runEventArchive. Call it before NewApp.
func SetRunEventArchive(fn func(runID, eventID, typ string, seq int64, data []byte)) {
	runEventListenerMu.Lock()
	runEventArchive = fn
	runEventListenerMu.Unlock()
}

func currentRunEventArchive() func(runID, eventID, typ string, seq int64, data []byte) {
	runEventListenerMu.RLock()
	defer runEventListenerMu.RUnlock()
	return runEventArchive
}

func currentRunEventListener() RunEventListener {
	runEventListenerMu.RLock()
	defer runEventListenerMu.RUnlock()
	return runEventListener
}

// IsTrustedNatsBus reports whether a NATS URL provides both transport
// encryption (tls://) and authentication (URL credentials or configured mTLS
// client certificate + key). F16-F5: terminal run events must not be trusted
// from a plaintext, unauthenticated bus.
func IsTrustedNatsBus(rawURL string) (bool, string) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return false, "invalid NATS URL"
	}
	switch strings.ToLower(u.Scheme) {
	case "tls":
	case "nats":
		return false, "plaintext nats:// transport (no TLS)"
	default:
		return false, "NATS URL scheme is not tls://"
	}
	hasUser := u.User != nil && u.User.Username() != ""
	hasMTLS := (strings.TrimSpace(os.Getenv("AEGIS_NATS_CLIENT_CERT")) != "" && strings.TrimSpace(os.Getenv("AEGIS_NATS_CLIENT_KEY")) != "") ||
		(strings.TrimSpace(os.Getenv("AEGIS_TLS_CLIENT_CERT")) != "" && strings.TrimSpace(os.Getenv("AEGIS_TLS_CLIENT_KEY")) != "")
	if !hasUser && !hasMTLS {
		return false, "no credentials in NATS URL"
	}
	return true, ""
}

// runStdoutBuffer is a bounded per-run tail buffer for stdout events.
type runStdoutBuffer struct {
	mu   sync.Mutex
	runs map[string][]byte
}

func (b *runStdoutBuffer) append(runID, text string) {
	if runID == "" || text == "" {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.runs == nil {
		b.runs = make(map[string][]byte)
	}
	if _, ok := b.runs[runID]; !ok && len(b.runs) >= tapMaxBufferedRuns {
		for k := range b.runs {
			delete(b.runs, k)
			break
		}
	}
	buf := append(b.runs[runID], text...)
	if len(buf) > tapStdoutMaxBytes {
		buf = buf[len(buf)-tapStdoutMaxBytes:]
	}
	b.runs[runID] = buf
}

func (b *runStdoutBuffer) take(runID string) string {
	b.mu.Lock()
	defer b.mu.Unlock()
	buf := b.runs[runID]
	delete(b.runs, runID)
	return string(buf)
}

func normalizeRunEventType(t string) string {
	return strings.ToLower(strings.TrimPrefix(t, "run."))
}

// deliverTap feeds the optional listener. It is a no-op when no listener is
// registered or when the bus connection is not trusted (TLS + credentials).
func (c *NatsConsumer) deliverTap(ev wireRunEvent, data []byte) {
	if c.tap == nil || !c.tapTrusted || ev.RunID == "" {
		return
	}
	typ := normalizeRunEventType(ev.Type)
	switch typ {
	case "stdout", "turn_event", "output.delta", "output.chunk":
		// Line-based stdout gets a newline separator; streaming deltas are
		// appended verbatim so fenced blocks split across chunks survive.
		raw := typ == "output.delta" || typ == "output.chunk"
		chunk := ev.Line
		if chunk == "" {
			chunk = ev.Text
		}
		if chunk == "" {
			chunk = ev.Delta
		}
		if chunk == "" {
			chunk = ev.contentText()
		}
		if chunk == "" {
			chunk = ev.assistantText()
		}
		if chunk != "" {
			if extracted, handled := extractClaudeStreamJSON(chunk); handled {
				chunk = extracted
				if chunk == "" {
					return
				}
				raw = false
			}
			if !raw && !strings.HasSuffix(chunk, "\n") {
				chunk += "\n"
			}
			c.stdout.append(ev.RunID, chunk)
		}
		return
	}
	var state string
	switch typ {
	case "completed", "finished":
		state = "completed"
	case "failed", "orphaned":
		state = "failed"
	case "cancelled":
		state = "cancelled"
	default:
		return
	}
	out := c.stdout.take(ev.RunID)
	if ev.ResultText != "" {
		if out != "" && !strings.HasSuffix(out, "\n") {
			out += "\n"
		}
		out += ev.ResultText
	}
	code := ""
	if state == "failed" {
		code = "run_failed"
	}
	if state == "cancelled" {
		code = "run_cancelled"
	}
	errMsg := ev.Error
	if len(errMsg) > 2048 {
		errMsg = strings.ToValidUTF8(errMsg[:2048], "")
	}
	c.tap(RunEvent{
		RunID: ev.RunID, TaskID: ev.TaskID, WorkspaceID: ev.WorkspaceID,
		Type: typ, Seq: ev.Seq, Terminal: true, State: state,
		OutputText: out, ErrCode: code, ErrMsg: errMsg, Data: data,
	})
}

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
	// tap is the optional F16 run-event listener. It is only invoked when
	// tapTrusted is true (TLS + credentials in the NATS URL).
	tap           RunEventListener
	tapTrusted    bool
	stdout        runStdoutBuffer
	fenceMu       sync.Mutex
	writeFence    *cluster.ClosedRunWriteFence
	statusHistory map[string][]string
	seenEvents    recentIDs
	// feeding is true while feed (run_feed.go) gives the hub its events.
	feeding atomic.Bool
}

// recentIDsMax bounds each of the two sets in recentIDs.
const recentIDsMax = 50_000

// recentIDs remembers the last 50,000 to 100,000 IDs. A node that lost NATS
// before it heard that an event was stored sends it again, possibly after the
// stream has stopped looking for repeats.
type recentIDs struct {
	mu       sync.Mutex
	cur, old map[string]struct{}
}

// add reports whether id is new. An empty id always is.
func (r *recentIDs) add(id string) bool {
	if id == "" {
		return true
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.cur[id]; ok {
		return false
	}
	if _, ok := r.old[id]; ok {
		return false
	}
	if r.cur == nil || len(r.cur) >= recentIDsMax {
		r.old, r.cur = r.cur, make(map[string]struct{})
	}
	r.cur[id] = struct{}{}
	return true
}

// cachedRunRecordReader is optionally implemented by durable RunStores (such as
// PostgresRunStore) so non-terminal streaming events do not issue a synchronous
// SQL SELECT on every line of agent stdout.
type cachedRunRecordReader interface {
	CachedRecord(runID string, maxAge time.Duration) (cluster.RunRecord, bool)
}

const nonTerminalRunReadCacheTTL = 2 * time.Second

func (c *NatsConsumer) lookupRunRecord(runID string, terminal bool) (cluster.RunRecord, bool) {
	if !terminal {
		if cr, ok := c.runStore.(cachedRunRecordReader); ok {
			return cr.CachedRecord(runID, nonTerminalRunReadCacheTTL)
		}
	}
	return c.runStore.Record(runID)
}
func (c *NatsConsumer) handlerContext() context.Context {
	if c.ctx == nil {
		return context.Background()
	}
	return c.ctx
}

func (c *NatsConsumer) fence() *cluster.ClosedRunWriteFence {
	c.fenceMu.Lock()
	defer c.fenceMu.Unlock()
	if c.writeFence == nil {
		c.writeFence = cluster.NewClosedRunWriteFence()
	}
	return c.writeFence
}

func (c *NatsConsumer) recordAndFoldStatus(runID, typ string) string {
	var evName string
	switch typ {
	case "queued":
		evName = "queued"
	case "started", "stdout", "turn", "auth_probe", "tool.invoked", "note", "turn_event", "output.delta", "output.chunk":
		evName = "started"
	case "completed", "finished":
		evName = "completed"
	case "failed":
		evName = "failed"
	case "cancelled":
		evName = "cancelled"
	case "orphaned":
		evName = "orphaned"
	default:
		return ""
	}
	c.fenceMu.Lock()
	if c.statusHistory == nil {
		c.statusHistory = make(map[string][]string)
	}
	if _, ok := c.statusHistory[runID]; !ok && len(c.statusHistory) >= tapMaxBufferedRuns {
		for k := range c.statusHistory {
			delete(c.statusHistory, k)
			break
		}
	}
	hist := append(c.statusHistory[runID], evName)
	if len(hist) > 64 {
		hist = hist[len(hist)-64:]
	}
	c.statusHistory[runID] = hist
	folded := cluster.FoldRunStatusEvents(hist)
	c.fenceMu.Unlock()

	switch folded {
	case "DONE":
		return cluster.RunCompleted
	case "ERROR":
		return cluster.RunFailed
	case "RUNNING":
		return cluster.RunRunning
	case "QUEUED":
		return cluster.RunQueued
	case "CANCELLED":
		return cluster.RunCancelled
	case "ORPHANED":
		return cluster.RunOrphaned
	default:
		return ""
	}
}

func isValidPermissionToken(s string) bool {
	return s != "" && !strings.ContainsAny(s, "*>. \t\r\n")
}

func isValidPermissionReplySubject(req PermissionRequestPayload) bool {
	if !isValidPermissionToken(req.WorkspaceID) || !isValidPermissionToken(req.RunID) || !isValidPermissionToken(req.RequestID) {
		return false
	}
	expected := fmt.Sprintf("aegis.v1.%s.run.%s.permission.reply.%s", req.WorkspaceID, req.RunID, req.RequestID)
	return req.ReplySubject == expected
}

// StartNatsConsumer connects to NATS at url and starts consuming
// `aegis.v1.*.run.>` into the given Hub. If NATS is down it starts when NATS is
// up.
//
// P1-F2-T2: uses a JetStream durable consumer with the (subject, seq)
// cursor that the F2 spec requires. If JetStream is unavailable on the
// server, falls back to core NATS with a loud warning log.
func StartNatsConsumer(url string, hub *stream.Hub, runStore cluster.RunStore, observer budget.RunObserver) (*NatsConsumer, error) {
	listener := currentRunEventListener()
	trusted := false
	if listener != nil {
		var reason string
		trusted, reason = IsTrustedNatsBus(url)
		if !trusted {
			if os.Getenv("AEGIS_DEV_AUTH") == "1" && os.Getenv("AEGIS_DEV_ALLOW_PLAINTEXT_TAP") == "1" {
				trusted = true
				log.Printf("nats_consumer: AEGIS_DEV_ALLOW_PLAINTEXT_TAP=1 — enabling F16 run-event tap on plaintext NATS (dev only; do NOT use in production)")
			} else {
				log.Printf("nats_consumer: WARNING F16 run-event tap DISABLED — NATS bus is untrusted (%s). Factory stages will never be seen to finish and will block on timeout. Use tls://user:password@host (deploy/nats), or for local development set AEGIS_DEV_AUTH=1 and AEGIS_DEV_ALLOW_PLAINTEXT_TAP=1", reason)
			}
		} else {
			log.Printf("nats_consumer: F16 run-event tap enabled (TLS + credentials present in NATS URL)")
		}
	}
	nc, err := natsconn.Connect(url, "run events")
	if err != nil {
		return nil, fmt.Errorf("nats connect: %w", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	c := &NatsConsumer{
		ctx:        ctx,
		cancel:     cancel,
		hub:        hub,
		runStore:   runStore,
		observer:   observer,
		tap:        listener,
		tapTrusted: trusted,
		writeFence: cluster.NewClosedRunWriteFence(),
	}
	go c.run(nc)
	return c, nil
}

func (c *NatsConsumer) Close() {
	c.cancel()
}

// publishToHubWithSubject ignores non-event control subjects (such as raw
// runID payloads on `aegis.v1.<ws>.run.cancel` and credential-bearing
// DispatchTask payloads on `...dispatch`) before frame validation/JSON decode.
func (c *NatsConsumer) publishToHubWithSubject(subject string, data []byte) {
	if strings.HasSuffix(subject, ".run.cancel") || strings.HasSuffix(subject, ".dispatch") {
		return
	}
	c.publishToHub(data)
}

// correctOutcome is a defensive guard: a host/ACP agent that exited non-zero must
// never fold into COMPLETED/DONE even if an older daemon emitted type="completed".
func (e *wireRunEvent) correctOutcome(typ string) string {
	if (typ != "completed" && typ != "finished") || e.ExitCode == 0 {
		return typ
	}
	if e.ExitCode == 130 {
		e.Type = "cancelled"
		return e.Type
	}
	e.Type = "failed"
	if e.Error == "" {
		e.Error = fmt.Sprintf("process exited with code %d", e.ExitCode)
	}
	return e.Type
}

// publishToHub is the local callback used by both the JetStream and
// the core-NATS paths; shared shape.
func (c *NatsConsumer) publishToHub(data []byte) {
	if _, misfit := stream.ReadFrame(data); misfit != nil {
		// Check if it is an ACP permission request envelope (handled below).
		var permCheck PermissionRequestPayload
		if err := json.Unmarshal(data, &permCheck); err != nil || permCheck.RequestID == "" {
			// DF-22 / R42: log only event name and offending field paths, never raw values.
			log.Printf("nats_consumer: %s", misfit.Error())
			return
		}
	}
	var ev wireRunEvent
	if err := json.Unmarshal(data, &ev); err != nil {
		log.Printf("nats_consumer: frame misfit (invalid json)")
		return
	}
	if ev.Type == "" {
		var permReq PermissionRequestPayload
		if json.Unmarshal(data, &permReq) == nil && permReq.RequestID != "" && permReq.ReplySubject != "" {
			if !isValidPermissionReplySubject(permReq) {
				log.Printf("nats_consumer: rejecting forged permission reply_subject=%q request_id=%q", permReq.ReplySubject, permReq.RequestID)
				return
			}
			if fn := currentPermissionRequestHandler(); fn != nil {
				parentCtx := c.ctx
				if parentCtx == nil {
					parentCtx = context.Background()
				}
				permCtx, cancel := context.WithTimeout(parentCtx, 5*time.Second)
				fn(permCtx, permReq)
				cancel()
			}
			return
		}
		// Not an event. The subject also carries the dispatches, which hold the
		// run's credentials and must not reach those who watch the run.
		return
	}
	if ev.RunID == "" || !c.seenEvents.add(ev.EventID) {
		return
	}
	// F17-Δ21 #312 + F17-Δ19 #267: Reject stale non-terminal writes after a run
	// closes, and fold real accumulated status history per run.
	typ := normalizeRunEventType(ev.Type)
	typ = ev.correctOutcome(typ)
	f := c.fence()
	if !f.AllowWrite(ev.RunID) {
		return
	}
	status := c.recordAndFoldStatus(ev.RunID, typ)
	if c.runStore != nil && status != "" {
		durationMS := ev.DurationMS
		isTerminal := cluster.Terminal(status)
		cancelActiveFn := currentCancelledRunActiveHandler()
		if isTerminal || cancelActiveFn != nil {
			if rec, ok := c.lookupRunRecord(ev.RunID, isTerminal); ok {
				if rec.Status == cluster.RunCancelled && !isTerminal && cancelActiveFn != nil {
					cancelActiveFn(c.handlerContext(), cmp.Or(rec.WorkspaceID, ev.WorkspaceID), ev.RunID)
				}
				if status == cluster.RunCompleted || status == cluster.RunFailed {
					// Read before the write below: a repeated terminal event must not
					// count the same run twice.
					if rec.Lane != "" && !rec.CreatedAt.IsZero() && !cluster.Terminal(rec.Status) {
						metrics.Default.ObserveLaneDuration(rec.Lane, time.Since(rec.CreatedAt))
						metrics.Default.RunsFinished.WithLabelValues(strings.ToLower(status)).Inc()
					}
				}
				if isTerminal && durationMS <= 0 && !rec.CreatedAt.IsZero() && !cluster.Terminal(rec.Status) {
					durationMS = time.Since(rec.CreatedAt).Milliseconds()
				}
			}
		}
		c.runStore.SetRecord(cluster.RunRecord{
			RunID:       ev.RunID,
			TaskID:      ev.TaskID,
			WorkspaceID: ev.WorkspaceID,
			Status:      status,
			Engine:      ev.Engine,
			Model:       ev.Model,
			NodeID:      ev.NodeID,
			CostUSD:     ev.CostUSD,
			DurationMS:  durationMS,
		})
	} else if c.runStore != nil && (ev.CostUSD > 0 || ev.DurationMS > 0 || ev.Engine != "" || ev.Model != "" || ev.NodeID != "") {
		c.runStore.SetRecord(cluster.RunRecord{
			RunID:       ev.RunID,
			TaskID:      ev.TaskID,
			WorkspaceID: ev.WorkspaceID,
			Engine:      ev.Engine,
			Model:       ev.Model,
			NodeID:      ev.NodeID,
			CostUSD:     ev.CostUSD,
			DurationMS:  ev.DurationMS,
		})
	}
	if status == cluster.RunCancelled {
		if fn := currentRunCancelledHandler(); fn != nil {
			ctx, cancel := context.WithTimeout(c.handlerContext(), 5*time.Second)
			fn(ctx, ev.RunID)
			cancel()
		}
	}
	if cluster.Terminal(status) {
		f.Close(ev.RunID)
		c.fenceMu.Lock()
		delete(c.statusHistory, ev.RunID)
		c.fenceMu.Unlock()
	}
	if t := ev.PromptTokens; t != nil {
		metrics.Default.AddPromptTokens(t.Uncached, t.CacheRead, t.CacheWrite)
	}
	// Budget accounting rides the same event stream. It is called before the
	// hub publish so a slow subscriber cannot delay a charge, and Observe
	// swallows its own errors: a NATS callback must not fail on accounting.
	if c.observer != nil {
		obsEv := budget.RunEvent{
			RunID:      ev.RunID,
			TaskID:     ev.TaskID,
			Type:       ev.Type,
			CostUSD:    ev.CostUSD,
			OccurredAt: ev.OccurredAt,
		}
		if cluster.Terminal(status) && len(data) > 0 {
			var diag struct {
				Engine     string `json:"engine"`
				Diagnostic struct {
					Category string `json:"category"`
					ResetsAt string `json:"resets_at"`
				} `json:"diagnostic"`
			}
			if json.Unmarshal(data, &diag) == nil {
				obsEv.Engine = diag.Engine
				obsEv.DiagnosticCategory = diag.Diagnostic.Category
				obsEv.ResetsAt = diag.Diagnostic.ResetsAt
			}
		}
		c.observer.Observe(obsEv)
	}
	// F16 tap rides next to the observer. It only receives events from a
	// trusted (TLS + credentials) bus and is nil unless registered.
	c.deliverTap(ev, data)
	if keep := currentRunEventArchive(); keep != nil {
		keep(ev.RunID, ev.EventID, ev.Type, ev.Seq, data)
	}

	if c.feeding.Load() {
		return
	}
	c.hub.Publish(stream.Event{
		RunID: ev.RunID,
		Seq:   int(ev.Seq),
		Type:  ev.Type,
		Data:  data,
		ID:    ev.EventID,
		End:   cluster.Terminal(status),
	})
	if cluster.Terminal(status) {
		c.hub.ScheduleClose(ev.RunID, stream.DefaultTerminalRetain)
	}
}

// tryJetStream attempts to create (or reuse) a JetStream stream +
// durable consumer. Returns the subscription, whether it is a push
// subscription (whose callback already processes messages), and any error.
func (c *NatsConsumer) tryJetStream(nc *nats.Conn) (*nats.Subscription, bool, error) {
	js, err := nc.JetStream()
	if err != nil {
		return nil, false, fmt.Errorf("jetstream not available: %w", err)
	}
	// 1. Look up our stream by name. If it exists with our subject
	//    filter, use it; if it exists with a different subject filter,
	//    that's a misconfig — fall back to core NATS with a loud log.
	streamInfo, err := js.StreamInfo(runEventsStream)
	if err != nil && !errors.Is(err, nats.ErrStreamNotFound) {
		return nil, false, fmt.Errorf("stream info: %w", err)
	}
	if streamInfo != nil {
		if !subjectsMatch(streamInfo.Config.Subjects, runEventsSubjects) {
			return nil, false, fmt.Errorf("stream %q exists with subjects %v (need %q)", runEventsStream, streamInfo.Config.Subjects, runEventsSubjects)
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
				return nil, false, fmt.Errorf("add stream: %w", err)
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
			c.publishToHubWithSubject(msg.Subject, msg.Data)
			_ = msg.AckSync()
		}, nats.Durable(runEventsConsumer), nats.ManualAck())
		if err != nil {
			return nil, false, fmt.Errorf("durable subscribe: %w", err)
		}
		log.Printf("nats_consumer: durable push consumer %q ready (stream=%q)", runEventsConsumer, runEventsStream)
		return sub, true, nil
	}
	log.Printf("nats_consumer: durable consumer %q ready (stream=%q)", runEventsConsumer, runEventsStream)
	return sub, false, nil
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

	durable := false // JetStream has worked, so it is only away
	for failures := 0; ; {
		if !nc.IsConnected() {
			// Asking now would look as if NATS had no JetStream.
			if !c.pause(200 * time.Millisecond) {
				return
			}
			continue
		}
		sub, isPush, err := c.tryJetStream(nc)
		if err == nil {
			durable, failures = true, 0
			stopFeed := c.startFeed(nc, sub)
			if isPush {
				<-c.ctx.Done()
				stopFeed()
				return
			}
			err = c.consumeJetStream(sub)
			stopFeed()
			if err == nil {
				return
			}
			log.Printf("nats_consumer: the durable consumer is gone (%v), setting it up again", err)
		} else if nc.IsConnected() && !durable {
			failures++
			if !errors.Is(err, nats.ErrTimeout) || failures >= jetStreamAttempts {
				// JetStream unavailable (server not configured for it, or the
				// wildcard consumer exists with incompatible params). Loudly
				// log the fallback so operators see it in production.
				log.Printf("nats_consumer: JetStream path unavailable (%v) — falling back to ephemeral core NATS. T2 (gateway-restart replay) is NOT durable in this mode.", err)
				break
			}
		} else if durable {
			if failures++; failures%30 == 1 {
				log.Printf("nats_consumer: run events are not arriving, trying again: %v", err)
			}
		}
		if !c.pause(time.Second) {
			return
		}
	}
	// Fallback: ephemeral core NATS. Same handler; no replay on restart.
	c.consumeCore(nc)
}

// jetStreamAttempts is how often a JetStream that does not answer is asked
// before the consumer does without it.
const jetStreamAttempts = 3

// pause waits and reports whether to go on.
func (c *NatsConsumer) pause(d time.Duration) bool {
	select {
	case <-c.ctx.Done():
		return false
	case <-time.After(d):
		return true
	}
}

// consumeJetStream processes messages from the durable consumer and
// acks each. Fetching from a (subject, seq) cursor — that's the F2
// replay contract. It returns nil on shutdown, and an error when the consumer no
// longer exists, as after NATS was restarted without its data.
func (c *NatsConsumer) consumeJetStream(sub *nats.Subscription) error {
	for {
		select {
		case <-c.ctx.Done():
			// Do NOT unsubscribe a DURABLE consumer on shutdown. Unsubscribe on a
			// durable consumer DELETES it, dropping the server-side ack cursor -
			// the next gateway would recreate it and replay from the start, which
			// breaks T2 resume-after-restart. Leaving it (and just closing this
			// NATS connection via run()'s defer) keeps the cursor server-side so a
			// restart resumes from the last ack.
			return nil
		default:
		}
		msgs, err := sub.Fetch(50)
		if err != nil {
			if errors.Is(err, nats.ErrTimeout) {
				continue
			}
			for _, gone := range []error{nats.ErrNoResponders, nats.ErrConsumerNotFound, nats.ErrConsumerDeleted, nats.ErrStreamNotFound} {
				if errors.Is(err, gone) {
					return err
				}
			}
			// Do NOT exit the consume loop on transient fetch errors
			// (e.g. Exceeded MaxWaiting) — log and keep consuming so
			// in-flight run events still reach the SSE hub.
			log.Printf("nats_consumer: fetch: %v (retrying)", err)
			c.pause(time.Second)
			continue
		}
		for _, msg := range msgs {
			c.publishToHubWithSubject(msg.Subject, msg.Data)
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
		c.publishToHubWithSubject(msg.Subject, msg.Data)
	})
	if err != nil {
		log.Printf("nats_consumer: subscribe: %v", err)
		return
	}
	<-c.ctx.Done()
	_ = sub.Unsubscribe()
}
