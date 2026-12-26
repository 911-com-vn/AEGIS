package cluster

import "testing"

func TestRunStateStoreOpsColumnsCarryOverAndMaxCost(t *testing.T) {
	s := NewRunStateStore()
	s.SetRecord(RunRecord{
		RunID:       "run_ops_1",
		TaskID:      "tsk_ops_1",
		WorkspaceID: "ws_ops",
		Status:      RunQueued,
		Engine:      "deepseek",
		Model:       "deepseek-chat",
		NodeID:      "node_ds_01",
	})

	// Mid-run cost note must not erase attribution or engine metadata.
	s.SetRecord(RunRecord{
		RunID:   "run_ops_1",
		Status:  RunRunning,
		CostUSD: 0.042,
	})
	// Lower or zero cost on a later/terminal event must never overwrite the max.
	s.SetRecord(RunRecord{
		RunID:      "run_ops_1",
		Status:     RunCompleted,
		CostUSD:    0.01,
		DurationMS: 12345,
	})
	// Subsequent empty duration must preserve recorded duration.
	s.SetRecord(RunRecord{
		RunID:  "run_ops_1",
		Status: RunCompleted,
	})

	rec, ok := s.Record("run_ops_1")
	if !ok {
		t.Fatal("expected run_ops_1 to exist")
	}
	if rec.Engine != "deepseek" {
		t.Fatalf("engine = %q, want deepseek", rec.Engine)
	}
	if rec.Model != "deepseek-chat" {
		t.Fatalf("model = %q, want deepseek-chat", rec.Model)
	}
	if rec.NodeID != "node_ds_01" {
		t.Fatalf("node_id = %q, want node_ds_01", rec.NodeID)
	}
	if rec.CostUSD != 0.042 {
		t.Fatalf("cost_usd = %v, want 0.042", rec.CostUSD)
	}
	if rec.DurationMS != 12345 {
		t.Fatalf("duration_ms = %d, want 12345", rec.DurationMS)
	}
}
