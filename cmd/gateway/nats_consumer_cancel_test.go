package gateway

import (
	"context"
	"testing"

	"github.com/aegis/aegis/internal/cluster"
	"github.com/aegis/aegis/internal/stream"
)

func TestNodeCancelledRunReachesTheHandler(t *testing.T) {
	runs := cluster.NewRunStateStore()
	c := &NatsConsumer{hub: stream.NewHub(), runStore: runs}
	var got []string
	SetRunCancelledHandler(func(_ context.Context, runID string) {
		// The run must be marked first, or its agent could still start another.
		if st, _ := runs.Get(runID); st != cluster.RunCancelled {
			t.Errorf("%s handled while %s", runID, st)
		}
		got = append(got, runID)
	})
	defer SetRunCancelledHandler(nil)
	c.publishToHub([]byte(`{"run_id":"run_1","task_id":"tsk_1","workspace_id":"ws","seq":1,"type":"started"}`))
	c.publishToHub([]byte(`{"run_id":"run_2","task_id":"tsk_1","workspace_id":"ws","seq":1,"type":"completed"}`))
	c.publishToHub([]byte(`{"run_id":"run_1","task_id":"tsk_1","workspace_id":"ws","seq":2,"type":"cancelled"}`))
	if len(got) != 1 || got[0] != "run_1" {
		t.Fatalf("handled %v", got)
	}
}
