package queue

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/aegis/aegis/internal/cluster"
	"github.com/hibiken/asynq"
)

const (
	// maxFailures is how many failed attempts, after the first, a run gets.
	maxFailures = 3
	// MaxNodeWait is how long a run stays queued for want of a node. A run that
	// starts much later than it was asked for may not be wanted any more.
	MaxNodeWait = time.Hour
	// A stage's own timeout runs while it waits, and the factory retries it.
	maxStageWait = 15 * time.Minute
	// A workload token lasts 15 minutes from when the run was prepared.
	maxTokenWait = 5 * time.Minute
	// reconnectGrace is how long after the gateway started a node that matches
	// may still be on its way back.
	reconnectGrace = 10 * time.Minute
)

// errWaiting marks an attempt that found no free node. It uses up no retry.
var errWaiting = errors.New("waiting for a node")

// CountsAsFailure is the asynq IsFailure of dispatch tasks.
func CountsAsFailure(err error) bool { return err != nil && !errors.Is(err, errWaiting) }

// GiveUpFunc is told about a run that will not be tried again.
type GiveUpFunc func(ctx context.Context, task DispatchTask, reason error)

// WithGiveUp reports runs that were never placed, so that they end visibly.
func (h *DispatchHandler) WithGiveUp(fn GiveUpFunc) *DispatchHandler {
	h.giveUp = fn
	return h
}

func waitLimit(task DispatchTask) time.Duration {
	if task.WorkloadToken != "" {
		return maxTokenWait
	}
	if id, _ := task.Context["work_item_id"].(string); id != "" {
		return maxStageWait
	}
	return MaxNodeWait
}

// settle decides what becomes of a run after a failed attempt.
func (h *DispatchHandler) settle(ctx context.Context, task DispatchTask, err error) error {
	waiting := errors.Is(err, errWaiting) || errors.Is(err, ErrNodeUnreachable) ||
		errors.Is(err, cluster.ErrNoNodesAvailable) || errors.Is(err, cluster.ErrMatchingNodeAway) ||
		(errors.Is(err, cluster.ErrNoMatchingNode) && time.Since(h.started) < reconnectGrace)
	final := errors.Is(err, asynq.SkipRetry)
	if waiting {
		if limit := waitLimit(task); !task.EnqueuedAt.IsZero() && time.Since(task.EnqueuedAt) > limit {
			final, err = true, fmt.Errorf("no node took the run within %s: %w", limit, err)
		}
	} else if retried, ok := asynq.GetRetryCount(ctx); ok && retried >= maxFailures {
		final = true
	}
	switch {
	case final:
		if h.giveUp != nil && task.RunID != "" {
			h.giveUp(ctx, task, err)
		}
		return fmt.Errorf("%w: %w", err, asynq.SkipRetry)
	case waiting:
		return fmt.Errorf("%w: %w", errWaiting, err)
	}
	return err
}
