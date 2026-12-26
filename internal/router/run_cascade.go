package router

import (
	"context"
	"errors"
	"fmt"
	"log"
	"time"

	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/cluster"
)

// runCascade stops the runs that an agent started from a run that was
// cancelled. Left alone they would keep working, and spending, for nobody.
type runCascade struct {
	runs   cluster.RunStore
	ledger audit.Ledger
}

// cancelCascade serves the callers of EmitRunCancel, which hold no run store.
var cancelCascade runCascade

// WireRunCancelCascade makes EmitRunCancel and StopChildRuns reach the runs
// below a cancelled run. Call it once, before serving.
func WireRunCancelCascade(runs cluster.RunStore, ledger audit.Ledger) {
	cancelCascade = runCascade{runs: runs, ledger: ledger}
}

// StopChildRuns stops every live run below runID.
func StopChildRuns(ctx context.Context, runID string) error {
	_, err := cancelCascade.stopBelow(ctx, runID, "system:run_cancel")
	return err
}

// stopBelow stops every live run below runID and returns their IDs. A run whose
// cancel could not be sent keeps its status, so calling again retries it.
//
// Set the parent's status first when it is known: Dispatch refuses a run below
// a cancelled one, which closes the gap between listing and cancelling.
func (c runCascade) stopBelow(ctx context.Context, runID, by string) ([]string, error) {
	if c.runs == nil {
		return nil, nil
	}
	root, ok := c.runs.Record(runID)
	if !ok || root.TaskID == "" {
		return nil, nil // a child always joins its parent's task
	}
	recs, err := c.runs.ListByTask(root.TaskID)
	if err != nil {
		return nil, fmt.Errorf("list the runs below %s: %w", runID, err)
	}
	children := map[string][]cluster.RunRecord{}
	for _, r := range recs {
		if r.ParentRunID != "" {
			children[r.ParentRunID] = append(children[r.ParentRunID], r)
		}
	}
	var stopped []string
	var errs []error
	seen := map[string]bool{runID: true}
	// A finished child may have live children of its own, so walk through it.
	for next := []string{runID}; len(next) > 0; next = next[1:] {
		for _, r := range children[next[0]] {
			if seen[r.RunID] {
				continue
			}
			seen[r.RunID] = true
			next = append(next, r.RunID)
			if !cluster.Stoppable(r.Status) {
				continue
			}
			if err := emitRunCancel(ctx, r.WorkspaceID, r.RunID); err != nil {
				errs = append(errs, fmt.Errorf("run.cancel for %s: %w", r.RunID, err))
				continue
			}
			c.markCancelled(ctx, r, by)
			stopped = append(stopped, r.RunID)
		}
	}
	return stopped, errors.Join(errs...)
}

// dropQueued marks a run that no node has yet. A node reports the end of a run it
// holds; this one is only stopped by the queue seeing that it was cancelled.
func (c runCascade) dropQueued(runID string) {
	if c.runs == nil {
		return
	}
	if rec, ok := c.runs.Record(runID); ok && rec.Status == cluster.RunQueued && rec.NodeID == "" {
		c.runs.SetRecord(cluster.RunRecord{RunID: runID, TaskID: rec.TaskID, WorkspaceID: rec.WorkspaceID, Status: cluster.RunCancelled})
	}
}

// markCancelled records that a run was told to stop.
func (c runCascade) markCancelled(ctx context.Context, rec cluster.RunRecord, by string) {
	c.runs.SetRecord(cluster.RunRecord{
		RunID: rec.RunID, TaskID: rec.TaskID, WorkspaceID: rec.WorkspaceID, Status: cluster.RunCancelled,
	})
	if RunCancelledHook != nil {
		RunCancelledHook(ctx, rec.RunID, by)
	}
	if c.ledger == nil {
		return
	}
	if _, err := c.ledger.Append(ctx, audit.Event{
		OccurredAt:  time.Now().UTC(),
		WorkspaceID: rec.WorkspaceID,
		TaskID:      rec.TaskID,
		RunID:       rec.RunID,
		PrincipalID: by,
		Action:      "run.cancel",
		Outcome:     "ok",
	}); err != nil {
		log.Printf("router: audit run.cancel of %s: %v", rec.RunID, err)
	}
}

// belowCancelled reports whether runID or a run above it was cancelled.
func belowCancelled(runs cluster.RunStore, runID string) bool {
	line, _ := cluster.Lineage(runs, runID)
	for _, r := range line {
		if r.Status == cluster.RunCancelled {
			return true
		}
	}
	return false
}
