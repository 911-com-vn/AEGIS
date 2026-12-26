package router

import (
	"testing"
	"time"

	"github.com/aegis/aegis/internal/cluster"
)

func TestRunSummaryMapIncludesOpsFields(t *testing.T) {
	now := time.Now().UTC()
	m := runSummaryMap(cluster.RunRecord{
		RunID:         "run_ops_summary",
		WorkspaceID:   "ws_default",
		Status:        cluster.RunCompleted,
		Lane:          "slow",
		PromptPreview: "fix bug",
		StartedBy:     "usr_admin",
		Engine:        "deepseek",
		Model:         "deepseek-chat",
		NodeID:        "node_ds_01",
		CostUSD:       0.125,
		DurationMS:    4200,
		CreatedAt:     now,
		UpdatedAt:     now,
	})
	if m["engine"] != "deepseek" {
		t.Fatalf("engine = %v, want deepseek", m["engine"])
	}
	if m["model"] != "deepseek-chat" {
		t.Fatalf("model = %v, want deepseek-chat", m["model"])
	}
	if m["node_id"] != "node_ds_01" {
		t.Fatalf("node_id = %v, want node_ds_01", m["node_id"])
	}
	if m["cost_usd"] != 0.125 {
		t.Fatalf("cost_usd = %v, want 0.125", m["cost_usd"])
	}
	if m["duration_ms"] != int64(4200) {
		t.Fatalf("duration_ms = %v, want 4200", m["duration_ms"])
	}

	empty := runSummaryMap(cluster.RunRecord{
		RunID:       "run_ops_empty",
		WorkspaceID: "ws_default",
		Status:      cluster.RunQueued,
		CreatedAt:   now,
	})
	for _, k := range []string{"engine", "model", "node_id", "cost_usd", "duration_ms"} {
		if _, exists := empty[k]; exists {
			t.Fatalf("expected %s to be omitted when empty/zero, got %v", k, empty[k])
		}
	}
}
