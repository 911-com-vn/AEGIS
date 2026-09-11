package queue

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/aegis/aegis/internal/cluster"
	"github.com/hibiken/asynq"
	"github.com/nats-io/nats.go"
)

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

// Close closes the underlying NATS connection.
func (p *NatsDispatchPublisher) Close() {
	if p != nil && p.nc != nil {
		p.nc.Close()
	}
}

// DispatchHandler processes dispatch:run Asynq tasks: it picks the
// least-loaded online node and publishes the dispatch to it over NATS.
type DispatchHandler struct {
	disp      *cluster.Dispatcher
	publisher DispatchPublisher
}

// NewDispatchHandler constructs the handler.
func NewDispatchHandler(disp *cluster.Dispatcher, publisher DispatchPublisher) *DispatchHandler {
	return &DispatchHandler{disp: disp, publisher: publisher}
}

// ProcessTask implements asynq.Handler. A nil/empty node (no online
// nodes) returns an error so Asynq retries the task.
func (h *DispatchHandler) ProcessTask(ctx context.Context, t *asynq.Task) error {
	var task DispatchTask
	if err := json.Unmarshal(t.Payload(), &task); err != nil {
		return fmt.Errorf("unmarshal dispatch task: %w", err)
	}
	nodeID, err := h.disp.PickNode(ctx)
	if err != nil {
		return fmt.Errorf("pick node: %w", err)
	}
	if err := h.publisher.PublishDispatch(ctx, nodeID, task); err != nil {
		return fmt.Errorf("publish dispatch: %w", err)
	}
	return nil
}
