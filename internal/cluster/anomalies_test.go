package cluster

import (
	"testing"
	"time"
)

func TestEvaluateAnomalies_EmptyAndPopulated(t *testing.T) {
	now := time.Unix(1_800_000_000, 0).UTC()

	empty := EvaluateAnomalies(AnomalyInputs{}, now)
	if empty.Severity != AnomalySeverityOK || empty.Count != 0 {
		t.Fatalf("expected ok/0, got %+v", empty)
	}

	rep := EvaluateAnomalies(AnomalyInputs{
		QuotaBreakers: []QuotaBreakerStatus{
			{Engine: "claude", Open: true, OpenUntil: now.Add(10 * time.Minute), ErrorCount: 3, Trips: 1, LastUpdatedAt: now},
		},
		AutoPaused: []AutoPausedAutomationSummary{
			{ID: "aut_1", WorkspaceID: "ws_1", ConsecutiveFailures: 3, Reason: "quota 429", PausedAt: now},
		},
		BurnRates: []BurnRateSummary{
			{Scope: "workspace", WorkspaceID: "ws_1", CurrentRuns: 50, LimitRuns: 60, Utilization: 50.0 / 60.0},
		},
		Nodes: []NodeStatus{
			{NodeID: "node_linux_01", Online: true, RAMUsedPct: 93.0, DiskFreeBytes: 3 * 1024 * 1024 * 1024, LastHeartbeat: now},
		},
		RecentOrphanedRuns: 2,
	}, now)

	if rep.Severity != AnomalySeverityCritical {
		t.Fatalf("expected critical severity, got %s", rep.Severity)
	}
	if rep.Count != 6 {
		t.Fatalf("expected 6 anomaly items (quota + autopause + burnrate + ram + disk + orphan), got %d: %+v", rep.Count, rep.Items)
	}
	// Critical items sorted before warn items
	if rep.Items[0].Severity != AnomalySeverityCritical {
		t.Fatalf("expected critical item first, got %+v", rep.Items[0])
	}
}
