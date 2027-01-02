package observability

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/aegis/aegis/internal/cluster"
)

// RootCauseLayer classifies the primary origin of an operational incident.
type RootCauseLayer string

const (
	LayerInfra    RootCauseLayer = "infra"
	LayerProvider RootCauseLayer = "provider"
	LayerPolicy   RootCauseLayer = "policy"
	LayerCode     RootCauseLayer = "code"
	LayerUnknown  RootCauseLayer = "unknown"
)

// IncidentStatus tracks the lifecycle of a correlated incident.
type IncidentStatus string

const (
	StatusOpen     IncidentStatus = "open"
	StatusAcked    IncidentStatus = "acked"
	StatusResolved IncidentStatus = "resolved"
)

// EvidenceStep is one timestamped causal fact contributing to an incident.
type EvidenceStep struct {
	Timestamp time.Time      `json:"timestamp"`
	Layer     RootCauseLayer `json:"layer"`
	Source    string         `json:"source"`
	Summary   string         `json:"summary"`
}

// IncidentRecord is a deduplicated, root-cause-attributed fleet incident.
type IncidentRecord struct {
	ID               string         `json:"id"`
	WorkspaceID      string         `json:"workspace_id"`
	Fingerprint      string         `json:"fingerprint"`
	Severity         string         `json:"severity"` // "warn" | "critical"
	Status           IncidentStatus `json:"status"`
	RootCauseLayer   RootCauseLayer `json:"root_cause_layer"`
	Title            string         `json:"title"`
	RootCauseSummary string         `json:"root_cause_summary"`
	SuggestedAction  string         `json:"suggested_action"`
	NodeID           string         `json:"node_id,omitempty"`
	RunID            string         `json:"run_id,omitempty"`
	WorkItemID       string         `json:"work_item_id,omitempty"`
	Confidence       float64        `json:"confidence"`
	Evidence         []EvidenceStep `json:"evidence"`
	OccurrenceCount  int            `json:"occurrence_count"`
	FirstSeenAt      time.Time      `json:"first_seen_at"`
	LastSeenAt       time.Time      `json:"last_seen_at"`
	ResolvedAt       *time.Time     `json:"resolved_at,omitempty"`
	NotifiedAt       *time.Time     `json:"notified_at,omitempty"`
}

// CorrelateInputs supplies live cross-layer snapshots to the RCA engine.
type CorrelateInputs struct {
	Anomalies        []cluster.AnomalyItem
	Nodes            []cluster.NodeStatus
	PreviouslyOnline map[string]cluster.NodeStatus
	RecentRuns       []cluster.RunRecord
	Now              time.Time
}

const rcaWindow = 90 * time.Second

// IncidentFingerprint derives a deterministic, stable dedup key for an incident.
func IncidentFingerprint(parts ...string) string {
	h := sha256.New()
	for i, p := range parts {
		if i > 0 {
			h.Write([]byte("|"))
		}
		h.Write([]byte(strings.TrimSpace(p)))
	}
	return "fp_" + hex.EncodeToString(h.Sum(nil)[:12])
}

// IncidentIDFor derives a deterministic primary ID from a fingerprint.
func IncidentIDFor(fingerprint string) string {
	return "inc_" + strings.TrimPrefix(fingerprint, "fp_")
}

// CorrelateIncidents fuses fleet anomalies, node heartbeat drops, and affected
// runs within a ±90s window into root-cause-attributed IncidentRecords.
func CorrelateIncidents(in CorrelateInputs) []IncidentRecord {
	now := in.Now.UTC()
	if now.IsZero() {
		now = time.Now().UTC()
	}

	onlineNow := make(map[string]cluster.NodeStatus, len(in.Nodes))
	for _, n := range in.Nodes {
		if n.Online {
			onlineNow[n.NodeID] = n
		}
	}

	byFP := make(map[string]IncidentRecord)
	add := func(rec IncidentRecord) {
		if rec.WorkspaceID == "" {
			rec.WorkspaceID = "ws_default"
		}
		if rec.Status == "" {
			rec.Status = StatusOpen
		}
		if rec.FirstSeenAt.IsZero() {
			rec.FirstSeenAt = now
		}
		if rec.LastSeenAt.IsZero() {
			rec.LastSeenAt = now
		}
		if rec.OccurrenceCount <= 0 {
			rec.OccurrenceCount = 1
		}
		if rec.ID == "" {
			rec.ID = IncidentIDFor(rec.Fingerprint)
		}
		byFP[rec.Fingerprint] = rec
	}

	// 1. Node offline transitions correlated with orphaned/failed runs on that node.
	var droppedNodeIDs []string
	for id := range in.PreviouslyOnline {
		if _, ok := onlineNow[id]; !ok {
			droppedNodeIDs = append(droppedNodeIDs, id)
		}
	}
	sort.Strings(droppedNodeIDs)
	for _, nodeID := range droppedNodeIDs {
		prev := in.PreviouslyOnline[nodeID]
		evidence := []EvidenceStep{
			{
				Timestamp: prev.LastHeartbeat.UTC(),
				Layer:     LayerInfra,
				Source:    "node_registry",
				Summary:   fmt.Sprintf("Node %s last heartbeat at %s (ram=%.1f%%, active_load=%d)", nodeID, prev.LastHeartbeat.UTC().Format(time.RFC3339), prev.RAMUsedPct, prev.ActiveLoad),
			},
			{
				Timestamp: now,
				Layer:     LayerInfra,
				Source:    "tunnel_heartbeat",
				Summary:   fmt.Sprintf("Node %s transitioned online -> offline", nodeID),
			},
		}
		affectedRuns := 0
		sampleRunID := ""
		for _, r := range in.RecentRuns {
			if r.NodeID != nodeID {
				continue
			}
			if r.Status != cluster.RunOrphaned && r.Status != cluster.RunFailed {
				continue
			}
			delta := now.Sub(r.UpdatedAt)
			if delta < -rcaWindow || delta > rcaWindow {
				continue
			}
			affectedRuns++
			if sampleRunID == "" {
				sampleRunID = r.RunID
			}
			evidence = append(evidence, EvidenceStep{
				Timestamp: r.UpdatedAt.UTC(),
				Layer:     LayerInfra,
				Source:    "run_store",
				Summary:   fmt.Sprintf("Run %s marked %s on %s within RCA window", r.RunID, r.Status, nodeID),
			})
		}

		severity := cluster.AnomalySeverityWarn
		if affectedRuns > 0 || prev.ActiveLoad > 0 {
			severity = cluster.AnomalySeverityCritical
		}
		summary := fmt.Sprintf("Node %s lost connectivity/heartbeat (possible host reboot, network drop, or provider auto-suspend).", nodeID)
		if affectedRuns > 0 {
			summary = fmt.Sprintf("Node %s went offline and caused %d run failure(s)/orphan(s); root cause is host availability, not agent code.", nodeID, affectedRuns)
		}
		fp := IncidentFingerprint("node_offline", nodeID)
		add(IncidentRecord{
			Fingerprint:      fp,
			Severity:         severity,
			RootCauseLayer:   LayerInfra,
			Title:            fmt.Sprintf("Node %s offline", nodeID),
			RootCauseSummary: summary,
			SuggestedAction:  fmt.Sprintf("Check host/Tailscale reachability and daemon service on %s (or wake VM if provider auto-suspended).", nodeID),
			NodeID:           nodeID,
			RunID:            sampleRunID,
			Confidence:       0.95,
			Evidence:         evidence,
			FirstSeenAt:      now,
			LastSeenAt:       now,
		})
	}

	// 2. Correlate WS5 fleet anomalies with structured root-cause attribution.
	for _, it := range in.Anomalies {
		layer, action, conf := classifyAnomaly(it)
		nodeID := extractNodeID(it.Title + " " + it.Detail)
		fp := IncidentFingerprint("anomaly", it.Kind, it.Title)
		obs := it.ObservedAt.UTC()
		if obs.IsZero() {
			obs = now
		}
		evidence := []EvidenceStep{
			{
				Timestamp: obs,
				Layer:     layer,
				Source:    "anomalies:" + it.Kind,
				Summary:   fmt.Sprintf("%s — %s", it.Title, it.Detail),
			},
		}
		if nodeID != "" {
			if st, ok := onlineNow[nodeID]; ok {
				evidence = append(evidence, EvidenceStep{
					Timestamp: st.LastHeartbeat.UTC(),
					Layer:     LayerInfra,
					Source:    "node_metrics",
					Summary:   fmt.Sprintf("Node %s telemetry: ram=%.1f%% cpu=%.2f active_runs=%d/%d", nodeID, st.RAMUsedPct, st.CPUPct, st.ActiveLoad, st.MaxConcurrency),
				})
			}
		}
		sev := it.Severity
		if sev != cluster.AnomalySeverityCritical {
			sev = cluster.AnomalySeverityWarn
		}
		add(IncidentRecord{
			Fingerprint:      fp,
			Severity:         sev,
			RootCauseLayer:   layer,
			Title:            it.Title,
			RootCauseSummary: it.Detail,
			SuggestedAction:  action,
			NodeID:           nodeID,
			Confidence:       conf,
			Evidence:         evidence,
			FirstSeenAt:      obs,
			LastSeenAt:       now,
		})
	}

	out := make([]IncidentRecord, 0, len(byFP))
	for _, rec := range byFP {
		out = append(out, rec)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Severity != out[j].Severity {
			return out[i].Severity == cluster.AnomalySeverityCritical
		}
		return out[i].Fingerprint < out[j].Fingerprint
	})
	return out
}

func classifyAnomaly(it cluster.AnomalyItem) (RootCauseLayer, string, float64) {
	switch it.Kind {
	case "engine_quota_cooldown":
		return LayerProvider, "Inspect provider rate limits/billing quota or wait for circuit breaker cooldown to expire; traffic will route to healthy engines.", 0.96
	case "node_high_ram", "node_low_disk", "orphan_spike", "reaped_containers":
		return LayerInfra, "Inspect host RAM/disk pressure, zombie containers, or daemon logs on the affected node; AIMD/reaper guards are active.", 0.90
	case "burn_rate_high":
		return LayerPolicy, "Review workspace/department run-rate and budget limits in Admin Console before hard quota enforcement triggers.", 0.92
	case "automation_auto_paused":
		return LayerCode, "Review consecutive automation failure logs and root-cause triage before re-enabling the schedule.", 0.85
	default:
		return LayerUnknown, "Inspect Admin Console anomalies and download a Support Bundle for deeper triage.", 0.60
	}
}

func extractNodeID(text string) string {
	for _, tok := range strings.Fields(text) {
		clean := strings.Trim(tok, ".,:;()[]{}\"'")
		if strings.HasPrefix(clean, "node_") {
			return clean
		}
	}
	return ""
}
