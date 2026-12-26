package queue

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"
	"sync"

	"github.com/aegis/aegis/internal/cluster"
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
	nc *nats.Conn
}

// NewNatsDispatchPublisher connects to NATS and returns a publisher.
func NewNatsDispatchPublisher(url string) (*NatsDispatchPublisher, error) {
	nc, err := nats.Connect(url)
	if err != nil {
		return nil, fmt.Errorf("nats connect: %w", err)
	}
	return &NatsDispatchPublisher{nc: nc}, nil
}

// PublishDispatch publishes the dispatch task to the node's subject.
func (p *NatsDispatchPublisher) PublishDispatch(_ context.Context, nodeID string, t DispatchTask) error {
	subject := fmt.Sprintf("aegis.v1.%s.run.%s.%s.dispatch", t.WorkspaceID, nodeID, t.RunID)
	payload, err := json.Marshal(t)
	if err != nil {
		return fmt.Errorf("marshal dispatch: %w", err)
	}
	return p.nc.Publish(subject, payload)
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
	unroutable  UnroutableFunc
	hostLimits  *HostLimits
	prioritySem *PrioritySemaphore
	turnSlots   *TurnSlots
	slotMu      sync.Mutex
	activeLanes map[string]int
}

// NewDispatchHandler constructs the handler.
func NewDispatchHandler(disp *cluster.Dispatcher, publisher DispatchPublisher) *DispatchHandler {
	h := &DispatchHandler{
		disp:        disp,
		publisher:   publisher,
		hostLimits:  NewHostLimits(64, 32),
		prioritySem: NewPrioritySemaphore(32),
		activeLanes: map[string]int{},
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

// WithCancelCheck drops queued runs that were cancelled before they started.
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

// ProcessTask implements asynq.Handler. A nil/empty node (no online
// nodes) or no node matching RunnerLabels/Isolation returns an error so Asynq
// retries the task (MaxRetry(3)); it never dispatches to an unmatched node.
func (h *DispatchHandler) ProcessTask(ctx context.Context, t *asynq.Task) error {
	var task DispatchTask
	if err := json.Unmarshal(t.Payload(), &task); err != nil {
		return fmt.Errorf("unmarshal dispatch task: %w", err)
	}
	if h.cancelled != nil && h.cancelled(task.RunID) {
		log.Printf("queue: run %s was cancelled while queued; not dispatching", task.RunID)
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
			return fmt.Errorf("host turn limit reached")
		}
		defer h.hostLimits.ReleaseTurn()
	}
	if h.turnSlots != nil && task.Lane != "" && !isHuman {
		if !h.turnSlots.MayStart(task.Lane) {
			return fmt.Errorf("turn slot busy for lane %s", task.Lane)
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
	nodeID, bind, err := h.pickNode(ctx, task, labels)
	if err != nil {
		return fmt.Errorf("pick node: %w", err)
	}
	if err := h.publisher.PublishDispatch(ctx, nodeID, task); err != nil {
		return fmt.Errorf("publish dispatch: %w", err)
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
