package queue

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/aegis/aegis/internal/cluster"
	"github.com/aegis/aegis/internal/natsconn"
	"github.com/hibiken/asynq"
	"github.com/nats-io/nats.go"
)

// ErrPrincipalSuspended is returned when a queued dispatch's principal was
// suspended before the task started executing (F17-Δ4 #2).
var ErrPrincipalSuspended = errors.New("principal suspended")

// PrincipalGuard re-validates a principal right before a queued run starts
// executing on a node (F17-Δ4 #2, adapted from OpenBot openbot-mcp.md).
type PrincipalGuard func(ctx context.Context, principalID string) error

// DispatchPublisher publishes a dispatch message to a node. The node
// daemon subscribes to aegis.v1.<ws>.run.<node_id>.<run_id>.dispatch
// (F1 D1 subject schema) and spawns a container for the run.
type DispatchPublisher interface {
	PublishDispatch(ctx context.Context, nodeID string, t DispatchTask) error
}

// NatsDispatchPublisher publishes dispatch messages over NATS.
type NatsDispatchPublisher struct {
	nc       *nats.Conn
	confirms *confirmations
	// Confirms reports whether a node asks for its runs (confirm.go). Older
	// nodes do not; their dispatches are sent without waiting, as is every one
	// while this is nil.
	Confirms func(nodeID string) bool
}

// NewNatsDispatchPublisher returns a publisher. NATS may still be down: until it
// is up, runs wait in the queue.
func NewNatsDispatchPublisher(url string) (*NatsDispatchPublisher, error) {
	nc, err := natsconn.Connect(url, "dispatch")
	if err != nil {
		return nil, fmt.Errorf("nats connect: %w", err)
	}
	confirms, err := newConfirmations(nc)
	if err != nil {
		nc.Close()
		return nil, fmt.Errorf("nats subscribe: %w", err)
	}
	return &NatsDispatchPublisher{nc: nc, confirms: confirms}, nil
}

// PublishDispatch publishes the dispatch task to the node's subject and waits
// until the node takes it. ErrNodeUnreachable means that it did not.
func (p *NatsDispatchPublisher) PublishDispatch(ctx context.Context, nodeID string, t DispatchTask) error {
	subject := fmt.Sprintf("aegis.v1.%s.run.%s.%s.dispatch", t.WorkspaceID, nodeID, t.RunID)
	payload, err := json.Marshal(t)
	if err != nil {
		return fmt.Errorf("marshal dispatch: %w", err)
	}
	if !p.nc.IsConnected() {
		// Publishing would only fill the client's buffer with stale copies.
		return fmt.Errorf("%w: the gateway is not connected to NATS", ErrNodeUnreachable)
	}
	if p.Confirms == nil || !p.Confirms(nodeID) {
		return p.nc.Publish(subject, payload)
	}
	reply, conf := p.confirms.expect()
	if err := p.nc.PublishRequest(subject, reply, payload); err != nil {
		p.confirms.decide(conf, err)
		return err
	}
	return p.confirms.await(ctx, conf)
}

// PublishRaw publishes bytes on an arbitrary subject (standby flags).
func (p *NatsDispatchPublisher) PublishRaw(subject string, payload []byte) error {
	if p == nil || p.nc == nil {
		return fmt.Errorf("nats publisher not configured")
	}
	return p.nc.Publish(subject, payload)
}

// PublishSteer publishes a live mid-turn steering payload to an active ACP run (F17-Δ4 #6).
func (p *NatsDispatchPublisher) PublishSteer(_ context.Context, workspaceID, runID string, payload []byte) error {
	if p == nil || p.nc == nil {
		return fmt.Errorf("nats publisher not configured")
	}
	subject := fmt.Sprintf("aegis.v1.%s.run.%s.steer", workspaceID, runID)
	return p.nc.Publish(subject, payload)
}

// Close closes the underlying NATS connection.
func (p *NatsDispatchPublisher) Close() {
	if p != nil && p.nc != nil {
		p.nc.Close()
	}
}

// DispatchHandler processes dispatch:run Asynq tasks: it picks the
// least-loaded online node and publishes the dispatch to it over NATS.
type DispatchHandler struct {
	disp         *cluster.Dispatcher
	publisher    DispatchPublisher
	guard        PrincipalGuard
	cancelled    func(runID string) bool
	onNodePicked func(runID, nodeID, engine, model string)
	affinity     NodeAffinity
	placements   Placements
	unroutable  UnroutableFunc
	attemptMu   sync.Mutex
	hostLimits  *HostLimits
	prioritySem *PrioritySemaphore
	turnSlots   *TurnSlots
	slotMu      sync.Mutex
	activeLanes map[string]int
	silentMu    sync.Mutex
	silent      map[string]time.Time // nodes that did not take a run, and when
	giveUp      GiveUpFunc
	started     time.Time
}

// NewDispatchHandler constructs the handler.
func NewDispatchHandler(disp *cluster.Dispatcher, publisher DispatchPublisher) *DispatchHandler {
	h := &DispatchHandler{
		disp:        disp,
		publisher:   publisher,
		hostLimits:  NewHostLimits(64, 32),
		prioritySem: NewPrioritySemaphore(32),
		activeLanes: map[string]int{},
		silent:      map[string]time.Time{},
		started:     time.Now(),
	}
	h.turnSlots = &TurnSlots{
		Limit: 32,
		IsRunning: func(lane string) bool {
			h.slotMu.Lock()
			defer h.slotMu.Unlock()
			return h.activeLanes[lane] > 0
		},
		Lanes: func() []string { return []string{"slow", "ops", "fast"} },
	}
	return h
}

// WithTurnSlots overrides the default human-first TurnSlots & HostLimits.
func (h *DispatchHandler) WithTurnSlots(slots *TurnSlots, limits *HostLimits) *DispatchHandler {
	if slots != nil {
		h.turnSlots = slots
	}
	if limits != nil {
		h.hostLimits = limits
	}
	return h
}

// WithPrincipalGuard installs a pre-dispatch authorization/suspension check.
func (h *DispatchHandler) WithPrincipalGuard(guard PrincipalGuard) *DispatchHandler {
	h.guard = guard
	return h
}

// WithCancelCheck drops queued runs that need no node any more: they were
// cancelled, or a node has them already.
func (h *DispatchHandler) WithCancelCheck(cancelled func(runID string) bool) *DispatchHandler {
	h.cancelled = cancelled
	return h
}

// WithNodeAssignedHook is invoked right after a dispatch is published to a node,
// so run_state records the selected node_id, engine, and model immediately.
func (h *DispatchHandler) WithNodeAssignedHook(fn func(runID, nodeID, engine, model string)) *DispatchHandler {
	h.onNodePicked = fn
	return h
}

// runnerLabelsFor builds the node selector for a dispatch: the task's
// RunnerLabels plus the W13 isolation marker for non-container tiers. The
// default "container" tier needs no label because every node runs the standard
// docker runtime; gvisor/microvm must be advertised as isolation:<tier> so a
// node without the runtime is never picked (no silent downgrade).
func runnerLabelsFor(task DispatchTask) ([]string, error) {
	labels := make([]string, 0, len(task.RunnerLabels)+1)
	for _, l := range task.RunnerLabels {
		// Factory dispatches name their isolation tier even when it is the
		// default. No node advertises it, because every node provides it.
		if !strings.EqualFold(strings.TrimSpace(l), "isolation:container") {
			labels = append(labels, l)
		}
	}
	switch iso := strings.ToLower(strings.TrimSpace(task.Isolation)); iso {
	case "", "container":
	case "gvisor", "microvm":
		labels = append(labels, "isolation:"+iso)
	default:
		return nil, fmt.Errorf("%w: unsupported isolation %q", cluster.ErrNoMatchingNode, task.Isolation)
	}
	return labels, nil
}

const (
	// silentFor is how long a node that did not take a run is only a last resort.
	silentFor = time.Minute
	// probeEvery limits how often such a node is asked. Each question can hold a
	// queue worker for confirmWait, which runs for other nodes need too.
	probeEvery = 10 * time.Second
)

// mayAsk reports whether nodeID can be sent a run now. For a silent node only
// one caller per probeEvery is told yes.
func (h *DispatchHandler) mayAsk(nodeID string) bool {
	h.silentMu.Lock()
	defer h.silentMu.Unlock()
	at, ok := h.silent[nodeID]
	if ok && time.Since(at) < probeEvery {
		return false
	}
	if ok {
		h.silent[nodeID] = time.Now()
	}
	return true
}

func (h *DispatchHandler) answered(nodeID string, err error) {
	h.silentMu.Lock()
	defer h.silentMu.Unlock()
	if errors.Is(err, ErrNodeUnreachable) {
		h.silent[nodeID] = time.Now()
	} else {
		delete(h.silent, nodeID)
	}
}

// Placements remembers which node a run was sent to, for the gateway that has to
// finish the dispatch when this one dies.
type Placements interface {
	// Node returns the node that the run was sent to, or "".
	Node(ctx context.Context, runID string) (string, error)
	// Offer is called before the run is sent, and Withdraw when the node did not
	// take it.
	Offer(ctx context.Context, runID, nodeID string) error
	Withdraw(ctx context.Context, runID, nodeID string) error
}

// WithPlacements makes a repeated dispatch go to the same node.
func (h *DispatchHandler) WithPlacements(p Placements) *DispatchHandler {
	h.placements = p
	return h
}

// offer sends the run to a node, with a note that it was sent there.
func (h *DispatchHandler) offer(ctx context.Context, nodeID string, task DispatchTask) error {
	if h.placements != nil && task.RunID != "" {
		if err := h.placements.Offer(ctx, task.RunID, nodeID); err != nil {
			return fmt.Errorf("note the node of the run: %w", err)
		}
	}
	err := h.publisher.PublishDispatch(ctx, nodeID, task)
	if err != nil && h.placements != nil && task.RunID != "" {
		if werr := h.placements.Withdraw(context.WithoutCancel(ctx), task.RunID, nodeID); werr != nil {
			log.Printf("queue: run %s: %v", task.RunID, werr)
		}
	}
	return err
}

// sendAgain handles a run that a gateway sent to nodeID before it died. The node
// may be working on it, so no other may get it. A node that knows the run
// takes it without starting it twice (node-daemon/known_runs.mjs).
func (h *DispatchHandler) sendAgain(ctx context.Context, nodeID string, task DispatchTask) error {
	if online, _ := h.disp.NodeFit(nodeID, nil, ""); !online {
		return fmt.Errorf("node %s may have run %s: %w", nodeID, task.RunID, cluster.ErrNoNodesAvailable)
	}
	if err := h.publisher.PublishDispatch(ctx, nodeID, task); err != nil {
		return fmt.Errorf("publish dispatch to %s again: %w", nodeID, err)
	}
	return nil
}

// place sends the run to a node that takes it, trying each candidate once.
func (h *DispatchHandler) place(ctx context.Context, task DispatchTask, labels []string) (string, func(), error) {
	if h.placements != nil && task.RunID != "" {
		nodeID, err := h.placements.Node(ctx, task.RunID)
		if err != nil {
			return "", nil, fmt.Errorf("node of the run: %w", err)
		}
		if nodeID != "" {
			return nodeID, h.binding(ctx, affinityKey(task), nodeID), h.sendAgain(ctx, nodeID, task)
		}
	}
	tried := map[string]bool{}
	var lastErr error
	for {
		nodeID, bind, err := h.pickNode(ctx, task, labels, tried)
		if lastErr != nil && (err != nil || tried[nodeID]) {
			return "", nil, lastErr
		}
		if err != nil {
			return "", nil, fmt.Errorf("pick node: %w", err)
		}
		if h.mayAsk(nodeID) {
			err = h.offer(ctx, nodeID, task)
			h.answered(nodeID, err)
			if err == nil {
				return nodeID, bind, nil
			}
			log.Printf("queue: run %s: publish dispatch to %s: %v", task.RunID, nodeID, err)
		} else {
			err = fmt.Errorf("%w: it did not answer a moment ago", ErrNodeUnreachable)
		}
		lastErr = fmt.Errorf("publish dispatch to %s: %w", nodeID, err)
		if !errors.Is(err, ErrNodeUnreachable) || ctx.Err() != nil {
			return "", nil, lastErr
		}
		tried[nodeID] = true
	}
}

// pickFree picks a node that was not tried, preferably not a silent one.
func (h *DispatchHandler) pickFree(ctx context.Context, task DispatchTask, labels []string, tried map[string]bool) (string, error) {
	h.silentMu.Lock()
	avoid := map[string]bool{}
	for id, at := range h.silent {
		if time.Since(at) < silentFor {
			avoid[id] = true
		}
	}
	h.silentMu.Unlock()
	if len(avoid) > 0 {
		for id := range tried {
			avoid[id] = true
		}
		if id, err := h.disp.PickNodeExcept(ctx, labels, task.Engine, avoid); err == nil {
			return id, nil
		}
	}
	return h.disp.PickNodeExcept(ctx, labels, task.Engine, tried)
}

// ProcessTask implements asynq.Handler. A nil/empty node (no online
// nodes) or no node matching RunnerLabels/Isolation returns an error so Asynq
// retries the task (see settle); it never dispatches to an unmatched node.
func (h *DispatchHandler) ProcessTask(ctx context.Context, t *asynq.Task) error {
	var task DispatchTask
	if err := json.Unmarshal(t.Payload(), &task); err != nil {
		return fmt.Errorf("unmarshal dispatch task: %w: %w", err, asynq.SkipRetry)
	}
	if err := h.dispatch(ctx, task); err != nil {
		return h.settle(ctx, task, err)
	}
	return nil
}

func (h *DispatchHandler) dispatch(ctx context.Context, task DispatchTask) error {
	if h.cancelled != nil && h.cancelled(task.RunID) {
		log.Printf("queue: run %s was cancelled or has started; not dispatching", task.RunID)
		return nil
	}
	// F17-Δ4 #2: re-check principal suspension right before dispatch so a
	// revoked/suspended caller cannot run already-queued work.
	if h.guard != nil && task.PrincipalID != "" {
		if err := h.guard(ctx, task.PrincipalID); err != nil {
			return fmt.Errorf("principal check: %w: %w", asynq.SkipRetry, err)
		}
	}
	// F17-Δ18 #254 + Δ4 #5 + Δ7 #16: PrioritySemaphore, TurnSlots & HostLimits.
	isHuman := strings.HasPrefix(task.PrincipalID, "usr_")
	if task.Context != nil {
		if okKind, _ := task.Context["origin_kind"].(string); strings.EqualFold(okKind, "human") {
			isHuman = true
		}
	}
	if h.prioritySem != nil {
		if err := h.prioritySem.Acquire(ctx, isHuman); err != nil {
			return fmt.Errorf("priority acquire: %w", err)
		}
		defer h.prioritySem.Release()
	}
	if h.hostLimits != nil {
		if !h.hostLimits.TryAcquireTurn() {
			return fmt.Errorf("%w: host turn limit reached", errWaiting)
		}
		defer h.hostLimits.ReleaseTurn()
	}
	if h.turnSlots != nil && task.Lane != "" && !isHuman {
		if !h.turnSlots.MayStart(task.Lane) {
			return fmt.Errorf("%w: turn slot busy for lane %s", errWaiting, task.Lane)
		}
	}
	if h.activeLanes != nil && task.Lane != "" {
		h.slotMu.Lock()
		h.activeLanes[task.Lane]++
		h.slotMu.Unlock()
		defer func(lane string) {
			h.slotMu.Lock()
			if h.activeLanes[lane] > 0 {
				h.activeLanes[lane]--
			}
			h.slotMu.Unlock()
		}(task.Lane)
	}
	labels, err := runnerLabelsFor(task)
	if err != nil {
		return fmt.Errorf("pick node: %w", err)
	}
	if slot, _ := task.Context["branch_slot"].(string); slot != "" && h.affinity != nil {
		// Attempts are queued together, and all have to be on the node that the
		// first of them binds. One at a time here, so that waiting for another
		// gateway never takes more than one database connection.
		h.attemptMu.Lock()
		defer h.attemptMu.Unlock()
		unlock, err := h.affinity.Lock(ctx, affinityKey(task))
		if err != nil {
			return fmt.Errorf("node affinity: %w", err)
		}
		defer unlock()
	}
	nodeID, bind, err := h.place(ctx, task, labels)
	if err != nil {
		return err
	}
	if h.onNodePicked != nil {
		h.onNodePicked(task.RunID, nodeID, task.Engine, task.Model)
	}
	if bind != nil {
		bind()
	}
	return nil
}

// NodeSelector returns the labels a run with these settings is matched on, so
// that a dry run can ask the same question as a dispatch.
func NodeSelector(runnerLabels []string, isolation string) ([]string, error) {
	return runnerLabelsFor(DispatchTask{RunnerLabels: runnerLabels, Isolation: isolation})
}
