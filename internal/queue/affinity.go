package queue

import (
	"context"
	"fmt"
	"log"

	"github.com/aegis/aegis/internal/cluster"
	"github.com/hibiken/asynq"
)

// NodeAffinity remembers which node holds the clone of a work item. A later
// stage sent elsewhere would start without the earlier stages' changes.
type NodeAffinity interface {
	Node(ctx context.Context, key string) (string, error)
	// Bind records the node of the first run; later calls keep the first one.
	Bind(ctx context.Context, key, nodeID string) error
	// Lock keeps other gateways from choosing a node for key until unlock.
	Lock(ctx context.Context, key string) (unlock func(), err error)
}

// UnroutableFunc is told about a run that no amount of retrying can place.
type UnroutableFunc func(ctx context.Context, task DispatchTask, reason string)

// WithAffinity keeps the stages of one work item on one node.
func (h *DispatchHandler) WithAffinity(affinity NodeAffinity, unroutable UnroutableFunc) *DispatchHandler {
	h.affinity, h.unroutable = affinity, unroutable
	return h
}

// affinityKey is the work item of a stage run. A foreman turn changes no code.
func affinityKey(task DispatchTask) string {
	if kind, _ := task.Context["kind"].(string); kind != "stage" {
		return ""
	}
	key, _ := task.Context["work_item_id"].(string)
	return key
}

// binding returns what records nodeID as the node of a work item.
func (h *DispatchHandler) binding(ctx context.Context, key, nodeID string) func() {
	if h.affinity == nil || key == "" {
		return nil
	}
	return func() {
		if err := h.affinity.Bind(ctx, key, nodeID); err != nil {
			log.Printf("queue: work item %s not pinned to %s: %v", key, nodeID, err)
		}
	}
}

// pickNode chooses the node of one run; bind is set when it still has to be
// recorded as the work item's node.
func (h *DispatchHandler) pickNode(ctx context.Context, task DispatchTask, labels []string, tried map[string]bool) (nodeID string, bind func(), err error) {
	key := affinityKey(task)
	pinned := ""
	if h.affinity != nil && key != "" {
		if pinned, err = h.affinity.Node(ctx, key); err != nil {
			return "", nil, fmt.Errorf("node affinity: %w", err)
		}
	}
	if pinned == "" {
		nodeID, err = h.pickFree(ctx, task, labels, tried)
		if err != nil || h.affinity == nil || key == "" {
			return nodeID, nil, err
		}
		return nodeID, h.binding(ctx, key, nodeID), nil
	}
	online, capable := h.disp.NodeFit(pinned, labels, task.Engine)
	switch {
	case !online:
		return "", nil, fmt.Errorf("node %s holds the clone of %s: %w", pinned, key, cluster.ErrNoNodesAvailable)
	case !capable:
		reason := fmt.Sprintf("node %s holds the clone of this work item and cannot run engine %q with labels %v", pinned, task.Engine, labels)
		if h.unroutable != nil {
			h.unroutable(ctx, task, reason)
		}
		return "", nil, fmt.Errorf("%s: %w", reason, asynq.SkipRetry)
	}
	return pinned, nil, nil
}
