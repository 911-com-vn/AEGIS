package observability

import (
	"testing"
	"time"

	"github.com/aegis/aegis/internal/cluster"
)

func TestCorrelateIncidentsNodeOfflineWithOrphanedRun(t *testing.T) {
	now := time.Date(2027, 1, 2, 10, 0, 0, 0, time.UTC)
	prev := map[string]cluster.NodeStatus{
		"node_linux_instabox1_01": {
			NodeID:        "node_linux_instabox1_01",
			Online:        true,
			ActiveLoad:    2,
			RAMUsedPct:    48.5,
			LastHeartbeat: now.Add(-35 * time.Second),
		},
	}
	runs := []cluster.RunRecord{
		{
			RunID:     "run_01",
			NodeID:    "node_linux_instabox1_01",
			Status:    cluster.RunOrphaned,
			UpdatedAt: now.Add(-10 * time.Second),
		},
		{
			RunID:     "run_old",
			NodeID:    "node_linux_instabox1_01",
			Status:    cluster.RunOrphaned,
			UpdatedAt: now.Add(-10 * time.Minute), // outside 90s window
		},
	}

	out := CorrelateIncidents(CorrelateInputs{
		Nodes:            nil, // instabox1 dropped offline
		PreviouslyOnline: prev,
		RecentRuns:       runs,
		Now:              now,
	})
	if len(out) != 1 {
		t.Fatalf("got %d incidents, want 1", len(out))
	}
	inc := out[0]
	if inc.RootCauseLayer != LayerInfra {
		t.Fatalf("RootCauseLayer = %q, want infra", inc.RootCauseLayer)
	}
	if inc.Severity != cluster.AnomalySeverityCritical {
		t.Fatalf("Severity = %q, want critical", inc.Severity)
	}
	if inc.NodeID != "node_linux_instabox1_01" || inc.RunID != "run_01" {
		t.Fatalf("unexpected node/run attribution: node=%q run=%q", inc.NodeID, inc.RunID)
	}
	if len(inc.Evidence) != 3 {
		t.Fatalf("expected 3 causal evidence steps (last heartbeat, drop, run_01), got %d", len(inc.Evidence))
	}
}

func TestCorrelateIncidentsClassifiesAnomalyLayers(t *testing.T) {
	now := time.Date(2027, 1, 2, 10, 5, 0, 0, time.UTC)
	out := CorrelateIncidents(CorrelateInputs{
		Anomalies: []cluster.AnomalyItem{
			{Kind: "engine_quota_cooldown", Severity: cluster.AnomalySeverityCritical, Title: `Engine "claude" in quota cooldown`, Detail: "429 storm", ObservedAt: now},
			{Kind: "burn_rate_high", Severity: cluster.AnomalySeverityWarn, Title: "Workspace ws_default burn rate 92%", Detail: "approaching cap", ObservedAt: now},
			{Kind: "node_high_ram", Severity: cluster.AnomalySeverityWarn, Title: "Node node_macos_macbook_01 high RAM", Detail: "94% used", ObservedAt: now},
		},
		Nodes: []cluster.NodeStatus{
			{NodeID: "node_macos_macbook_01", Online: true, RAMUsedPct: 94.0, ActiveLoad: 3, MaxConcurrency: 20, LastHeartbeat: now},
		},
		Now: now,
	})
	if len(out) != 3 {
		t.Fatalf("got %d incidents, want 3", len(out))
	}
	layers := map[RootCauseLayer]bool{}
	for _, inc := range out {
		layers[inc.RootCauseLayer] = true
		if inc.NodeID == "node_macos_macbook_01" && len(inc.Evidence) < 2 {
			t.Fatalf("expected node telemetry evidence attached to node_high_ram incident")
		}
	}
	for _, want := range []RootCauseLayer{LayerProvider, LayerPolicy, LayerInfra} {
		if !layers[want] {
			t.Fatalf("missing expected root cause layer %q in %+v", want, out)
		}
	}
}
