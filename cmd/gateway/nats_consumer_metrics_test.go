package gateway

import (
	"testing"
	"time"

	"github.com/aegis/aegis/internal/cluster"
	"github.com/aegis/aegis/internal/metrics"
	"github.com/aegis/aegis/internal/stream"
	"github.com/prometheus/client_golang/prometheus/testutil"
)

func TestRunEventsFeedOpsMetrics(t *testing.T) {
	runs := cluster.NewRunStateStore()
	runs.SetRecord(cluster.RunRecord{RunID: "run_m", WorkspaceID: "ws", Lane: "slow", Status: cluster.RunQueued, CreatedAt: time.Now()})
	c := &NatsConsumer{hub: stream.NewHub(), runStore: runs}
	read := metrics.Default.PromptTokens.WithLabelValues("cache_read")
	done := metrics.Default.RunsFinished.WithLabelValues("completed")
	read0, done0 := testutil.ToFloat64(read), testutil.ToFloat64(done)
	for _, ev := range []string{
		`{"run_id":"run_m","type":"run.note","prompt_tokens":{"uncached":5,"cache_read":90,"cache_write":5}}`,
		`{"run_id":"run_m","type":"completed"}`,
		`{"run_id":"run_m","type":"completed"}`,
	} {
		c.publishToHub([]byte(ev))
	}
	if got := testutil.ToFloat64(read) - read0; got != 90 {
		t.Errorf("cache_read %v want 90", got)
	}
	if got := testutil.ToFloat64(done) - done0; got != 1 {
		t.Errorf("completed %v want 1", got)
	}
}
