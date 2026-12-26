package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"time"

	"github.com/aegis/aegis/internal/cluster"
	"github.com/aegis/aegis/internal/queue"
)

// confirmsDispatch tells the publisher which nodes ask for their runs.
func confirmsDispatch(reg *cluster.Registry) func(nodeID string) bool {
	return func(nodeID string) bool {
		n, ok := reg.Get(nodeID)
		return ok && n.ConfirmsDispatch
	}
}

// failUnplaced ends a run that no node took, with the event a node would have
// sent, so that the run record, its watchers and the factory all learn of it.
func failUnplaced(publish func(subject string, payload []byte) error, runs cluster.RunStore) queue.GiveUpFunc {
	return func(_ context.Context, task queue.DispatchTask, reason error) {
		log.Printf("gatewayd: run %s failed before it started: %v", task.RunID, reason)
		if status, ok := runs.Get(task.RunID); ok && cluster.Terminal(status) && status != cluster.RunOrphaned {
			return
		}
		data, err := json.Marshal(map[string]any{
			"schema_version": "1.0", "event_id": "evt_unplaced_" + task.RunID, "seq": 1,
			"occurred_at": time.Now().UTC(), "workspace_id": task.WorkspaceID, "task_id": task.TaskID,
			"run_id": task.RunID, "engine": task.Engine, "type": "failed", "status": "FAILED",
			"error": reason.Error(),
		})
		if err == nil {
			err = publish(fmt.Sprintf("aegis.v1.%s.run.gateway.%s.failed", task.WorkspaceID, task.RunID), data)
		}
		if err != nil {
			log.Printf("gatewayd: reporting run %s: %v", task.RunID, err)
			runs.SetRecord(cluster.RunRecord{RunID: task.RunID, Status: cluster.RunFailed})
		}
	}
}

// waitingRuns are the runs that may still be queued for a node: they were not
// lost when the gateway stopped.
func waitingRuns(runs cluster.RunStore, now time.Time) map[string]bool {
	recs, err := runs.ListAll()
	if err != nil {
		return nil
	}
	out := map[string]bool{}
	for _, r := range recs {
		if r.Status == cluster.RunQueued && r.NodeID == "" && now.Sub(r.CreatedAt) < queue.MaxNodeWait+5*time.Minute {
			out[r.RunID] = true
		}
	}
	return out
}
