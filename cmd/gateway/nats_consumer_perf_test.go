package gateway

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/cluster"
	"github.com/aegis/aegis/internal/stream"
)

type countingRunStore struct {
	*cluster.RunStateStore
	mu                      sync.Mutex
	cachedAt                map[string]time.Time
	recordCalls, cachedHits atomic.Int64
}

func newCountingRunStore() *countingRunStore {
	return &countingRunStore{RunStateStore: cluster.NewRunStateStore(), cachedAt: map[string]time.Time{}}
}
func (s *countingRunStore) Record(id string) (cluster.RunRecord, bool) {
	s.recordCalls.Add(1)
	rec, ok := s.RunStateStore.Record(id)
	if ok {
		s.mu.Lock()
		s.cachedAt[id] = time.Now()
		s.mu.Unlock()
	}
	return rec, ok
}
func (s *countingRunStore) CachedRecord(id string, maxAge time.Duration) (cluster.RunRecord, bool) {
	s.mu.Lock()
	ts, ok := s.cachedAt[id]
	s.mu.Unlock()
	if ok && time.Since(ts) < maxAge {
		s.cachedHits.Add(1)
		return s.RunStateStore.Record(id)
	}
	return s.Record(id)
}
func (s *countingRunStore) SetRecord(rec cluster.RunRecord) {
	s.RunStateStore.SetRecord(rec)
	s.mu.Lock()
	s.cachedAt[rec.RunID] = time.Now()
	s.mu.Unlock()
}

func TestPublishToHubStdoutBurstAvoidsPerLineDBReads(t *testing.T) {
	store := newCountingRunStore()
	store.SetRecord(cluster.RunRecord{RunID: "run_burst", TaskID: "tsk_burst", WorkspaceID: "ws_burst", Status: cluster.RunRunning, CreatedAt: time.Now()})
	c := &NatsConsumer{hub: stream.NewHub(), runStore: store, writeFence: cluster.NewClosedRunWriteFence()}
	var cancelAlerts atomic.Int64
	SetCancelledRunActiveHandler(func(_ context.Context, _, _ string) { cancelAlerts.Add(1) })
	defer SetCancelledRunActiveHandler(nil)

	for i := 0; i < 1000; i++ {
		c.publishToHub([]byte(fmt.Sprintf(`{"run_id":"run_burst","task_id":"tsk_burst","workspace_id":"ws_burst","seq":%d,"type":"output.delta","delta":"line %d\n"}`, i+1, i)))
	}
	if store.recordCalls.Load() > 1 || store.cachedHits.Load() < 999 {
		t.Fatalf("recordCalls=%d cachedHits=%d", store.recordCalls.Load(), store.cachedHits.Load())
	}
	store.SetRecord(cluster.RunRecord{RunID: "run_burst", Status: cluster.RunCancelled})
	c.publishToHub([]byte(`{"run_id":"run_burst","task_id":"tsk_burst","workspace_id":"ws_burst","seq":1001,"type":"output.delta","delta":"late\n"}`))
	before := store.recordCalls.Load()
	c.publishToHub([]byte(`{"run_id":"run_burst","task_id":"tsk_burst","workspace_id":"ws_burst","seq":1002,"type":"completed"}`))
	if cancelAlerts.Load() != 1 || store.recordCalls.Load() != before+1 {
		t.Fatalf("cancelAlerts=%d recordCalls=%d->%d", cancelAlerts.Load(), before, store.recordCalls.Load())
	}
}

func BenchmarkPublishToHub_StdoutBurst(b *testing.B) {
	store := newCountingRunStore()
	store.SetRecord(cluster.RunRecord{RunID: "run_bench", TaskID: "tsk_bench", WorkspaceID: "ws_bench", Status: cluster.RunRunning, CreatedAt: time.Now()})
	c := &NatsConsumer{hub: stream.NewHub(), runStore: store, writeFence: cluster.NewClosedRunWriteFence()}
	SetCancelledRunActiveHandler(func(_ context.Context, _, _ string) {})
	defer SetCancelledRunActiveHandler(nil)
	payloads := make([][]byte, 1024)
	for i := range payloads {
		payloads[i] = []byte(fmt.Sprintf(`{"run_id":"run_bench","task_id":"tsk_bench","workspace_id":"ws_bench","seq":%d,"type":"output.delta","delta":"hello\n"}`, i+1))
	}
	b.ResetTimer()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		c.publishToHub(payloads[i&1023])
	}
	b.ReportMetric(float64(store.recordCalls.Load())/float64(b.N), "record_queries/op")
}
