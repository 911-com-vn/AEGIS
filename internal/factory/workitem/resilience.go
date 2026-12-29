package workitem

import (
	"context"
	"log"
	"time"

	"github.com/aegis/aegis/internal/factory/blueprint"
	"github.com/aegis/aegis/internal/factory/definition"
	"github.com/aegis/aegis/internal/queue"
)

const (
	// maxStageRetries is how often a failed stage run is run again.
	maxStageRetries = 2
	// maxStageEntries caps how many runs one stage of a work item may start,
	// so a blueprint cycle cannot run forever.
	maxStageEntries = 10
	// dispatchGrace is how long a committed run may wait to be marked sent.
	dispatchGrace = time.Minute

	errEnqueueFailed = "enqueue_failed"
	errDispatchLost  = "dispatch_lost"
	errRunCancelled  = "run_cancelled"
	errStageTimeout  = "stage_timeout"
	// ErrNodeIncapable marks a run the work item's node cannot take. Running it
	// again would meet the same node.
	ErrNodeIncapable = "node_incapable"
	// ErrNodeLost marks a run whose node was given up. It is no attempt at the
	// work: the stage runs again at another node (relocate.go).
	ErrNodeLost = "node_lost"
)

type afterCommitKey struct{}

type sendQueue = []func(context.Context)

// withAfterCommit returns a context that collects work to run once the
// transaction commits. owner is false when an outer call already collects.
func withAfterCommit(ctx context.Context, into *sendQueue) (context.Context, bool) {
	if _, ok := ctx.Value(afterCommitKey{}).(*sendQueue); ok {
		return ctx, false
	}
	return context.WithValue(ctx, afterCommitKey{}, into), true
}

// afterCommit queues fn, or runs it now when nothing collects. fn gets a
// context outside the transaction.
func afterCommit(ctx context.Context, fn func(context.Context)) {
	if q, ok := ctx.Value(afterCommitKey{}).(*sendQueue); ok {
		*q = append(*q, fn)
		return
	}
	fn(ctx)
}

// svcSend puts a committed stage run on the queue.
func (s *Service) svcSend(ctx context.Context, sr StageRun, task queue.DispatchTask) {
	_, sendErr := s.cfg.Enqueuer.Enqueue(ctx, task)
	if sendErr == nil {
		if err := s.cfg.Store.MarkStageRunRunning(ctx, sr.ID); err != nil {
			log.Printf("workitem: mark running wi=%s run=%s: %v", sr.WorkItemID, sr.RunID, err)
		}
		return
	}
	log.Printf("workitem: dispatch_failed wi=%s stage=%s worker=%s: %v", sr.WorkItemID, sr.Stage, sr.Worker, sendErr)
	claimed, err := s.cfg.Store.ClaimStageRunTerminal(ctx, sr.ID, "failed", "", nil, errEnqueueFailed, sendErr.Error())
	if err == nil && claimed != nil {
		err = s.advance(ctx, sr.WorkItemID)
	}
	if err != nil {
		log.Printf("workitem: record dispatch failure wi=%s run=%s: %v", sr.WorkItemID, sr.RunID, err)
	}
}

func (s *Service) svcCancelRun(ctx context.Context, workspaceID, runID string) {
	if s.cfg.CancelRun == nil {
		return
	}
	if err := s.cfg.CancelRun(ctx, workspaceID, runID); err != nil {
		log.Printf("workitem: cancel run %s: %v", runID, err)
	}
}

// svcAbandonRun fails a run that will never report back and handles it like
// any other failed run.
func (s *Service) svcAbandonRun(ctx context.Context, wi *WorkItem, sr StageRun, c *blueprint.Compiled, snap definition.Snapshot, code string) error {
	claimed, err := s.cfg.Store.ClaimStageRunTerminal(ctx, sr.ID, "failed", "", nil, code, code)
	if err != nil || claimed == nil {
		return err
	}
	s.svcCancelRun(ctx, wi.WorkspaceID, sr.RunID)
	return s.svcHandleTerminalRun(ctx, wi, *claimed, c, snap)
}

// svcMayRetry allows maxStageRetries retries for each series of failures in a
// row. A run someone cancelled is not retried.
func (s *Service) svcMayRetry(ctx context.Context, sr StageRun) (bool, error) {
	if sr.State != "failed" || sr.ErrorCode == errRunCancelled || sr.ErrorCode == ErrNodeIncapable {
		return false, nil
	}
	runs, err := s.cfg.Store.ListStageRuns(ctx, sr.WorkItemID)
	if err != nil {
		return false, err
	}
	failures := 0
	for _, r := range svcAttempts(runs) {
		if r.Kind != KindStage || r.Stage != sr.Stage {
			continue
		}
		if r.State == "failed" {
			failures++
		} else {
			failures = 0
		}
	}
	return failures%(maxStageRetries+1) != 0, nil
}

func (s *Service) svcStageEntries(ctx context.Context, wiID, stage string) (int, error) {
	runs, err := s.cfg.Store.ListStageRuns(ctx, wiID)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, r := range svcAttempts(runs) {
		// A person let a stage that asked start again.
		if r.Kind == KindStage && r.Stage == stage && r.ErrorCode != errNeedsInput {
			n++
		}
	}
	return n, nil
}
