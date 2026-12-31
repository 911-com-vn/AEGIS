package cluster

import (
	"fmt"
	"sort"
	"time"
)

const (
	AnomalySeverityOK       = "ok"
	AnomalySeverityWarn     = "warn"
	AnomalySeverityCritical = "critical"

	nodeRAMWarnPct         = 85.0
	nodeDiskWarnFreeBytes  = int64(5) * 1024 * 1024 * 1024 // 5 GiB
	orphanSpikeWindow      = time.Hour
	orphanCriticalCount    = 5
)

// AnomalyItem is one actionable fleet health anomaly surfaced on
// GET /api/v1/system/anomalies and optional webhook digests (WS5).
type AnomalyItem struct {
	Kind       string    `json:"kind"`
	Severity   string    `json:"severity"` // "warn" | "critical"
	Title      string    `json:"title"`
	Detail     string    `json:"detail"`
	Link       string    `json:"link"`
	ObservedAt time.Time `json:"observed_at"`
}

// AnomalyReport is the JSON response for GET /api/v1/system/anomalies.
type AnomalyReport struct {
	Severity    string        `json:"severity"` // "ok" | "warn" | "critical"
	Count       int           `json:"count"`
	Items       []AnomalyItem `json:"items"`
	EvaluatedAt time.Time     `json:"evaluated_at"`
}

// AutoPausedAutomationSummary is a minimal projection so cluster does not
// import internal/automation (preserving zero import cycles / R15).
type AutoPausedAutomationSummary struct {
	ID                  string
	WorkspaceID         string
	ConsecutiveFailures int
	Reason              string
	PausedAt            time.Time
}

// BurnRateSummary mirrors budget.BurnRateAlertItem without importing internal/budget.
type BurnRateSummary struct {
	Scope       string
	WorkspaceID string
	CurrentRuns int
	LimitRuns   int
	Utilization float64
}

// AnomalyInputs holds live snapshots evaluated into an AnomalyReport.
type AnomalyInputs struct {
	QuotaBreakers        []QuotaBreakerStatus
	AutoPaused           []AutoPausedAutomationSummary
	BurnRates            []BurnRateSummary
	Nodes                []NodeStatus
	RecentOrphanedRuns   int
	ReapedContainerCount func(NodeStatus) int64 // optional override
}

// EvaluateAnomalies aggregates live self-protection signals into a sorted,
// deterministic AnomalyReport.
func EvaluateAnomalies(in AnomalyInputs, now time.Time) AnomalyReport {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	items := make([]AnomalyItem, 0)

	// 1. Provider / Engine 429 Quota Circuit Breakers
	for _, qb := range in.QuotaBreakers {
		if !qb.Open {
			continue
		}
		items = append(items, AnomalyItem{
			Kind:       "engine_quota_cooldown",
			Severity:   AnomalySeverityCritical,
			Title:      fmt.Sprintf("Engine %q in provider quota/429 cooldown", qb.Engine),
			Detail:     fmt.Sprintf("%d recent quota errors (trips=%d); paused until %s", qb.ErrorCount, qb.Trips, qb.OpenUntil.UTC().Format(time.RFC3339)),
			Link:       "/admin/runs",
			ObservedAt: qb.LastUpdatedAt,
		})
	}

	// 2. Auto-Paused Automations
	for _, ap := range in.AutoPaused {
		items = append(items, AnomalyItem{
			Kind:       "automation_auto_paused",
			Severity:   AnomalySeverityCritical,
			Title:      fmt.Sprintf("Automation %s auto-paused", ap.ID),
			Detail:     fmt.Sprintf("workspace=%s failures=%d: %s", ap.WorkspaceID, ap.ConsecutiveFailures, ap.Reason),
			Link:       "/admin/automations",
			ObservedAt: ap.PausedAt,
		})
	}

	// 3. Burn-Rate Ceilings (>=80% warn, >=100% critical)
	for _, br := range in.BurnRates {
		sev := AnomalySeverityWarn
		if br.Utilization >= 1.0 {
			sev = AnomalySeverityCritical
		}
		scopeLabel := "Global fleet"
		if br.Scope == "workspace" && br.WorkspaceID != "" {
			scopeLabel = fmt.Sprintf("Workspace %s", br.WorkspaceID)
		}
		items = append(items, AnomalyItem{
			Kind:       "burn_rate_high",
			Severity:   sev,
			Title:      fmt.Sprintf("%s at %.0f%% hourly run ceiling", scopeLabel, br.Utilization*100),
			Detail:     fmt.Sprintf("%d / %d runs in the last hour", br.CurrentRuns, br.LimitRuns),
			Link:       "/admin/runs",
			ObservedAt: now,
		})
	}

	// 4. Node Resource Pressure & Orphan Container Reaps
	for _, n := range in.Nodes {
		if !n.Online {
			continue
		}
		if n.RAMUsedPct >= DefaultNodeRAMHardLimitPct {
			items = append(items, AnomalyItem{
				Kind:       "node_resource_pressure",
				Severity:   AnomalySeverityCritical,
				Title:      fmt.Sprintf("Node %s RAM critical (%.1f%%)", n.NodeID, n.RAMUsedPct),
				Detail:     "Node has reached the hard RAM scheduling limit and is refusing dispatches.",
				Link:       "/admin/nodes",
				ObservedAt: n.LastHeartbeat,
			})
		} else if n.RAMUsedPct >= nodeRAMWarnPct {
			items = append(items, AnomalyItem{
				Kind:       "node_resource_pressure",
				Severity:   AnomalySeverityWarn,
				Title:      fmt.Sprintf("Node %s RAM elevated (%.1f%%)", n.NodeID, n.RAMUsedPct),
				Detail:     "RAM utilization is above 85%; monitor running containers.",
				Link:       "/admin/nodes",
				ObservedAt: n.LastHeartbeat,
			})
		}
		if n.DiskFreeBytes > 0 && n.DiskFreeBytes < DefaultNodeMinFreeDiskBytes {
			items = append(items, AnomalyItem{
				Kind:       "node_resource_pressure",
				Severity:   AnomalySeverityCritical,
				Title:      fmt.Sprintf("Node %s disk critically low (%.2f GiB free)", n.NodeID, float64(n.DiskFreeBytes)/(1024*1024*1024)),
				Detail:     "Free disk is below 2 GiB; node is refusing new dispatches.",
				Link:       "/admin/nodes",
				ObservedAt: n.LastHeartbeat,
			})
		} else if n.DiskFreeBytes > 0 && n.DiskFreeBytes < nodeDiskWarnFreeBytes {
			items = append(items, AnomalyItem{
				Kind:       "node_resource_pressure",
				Severity:   AnomalySeverityWarn,
				Title:      fmt.Sprintf("Node %s disk low (%.2f GiB free)", n.NodeID, float64(n.DiskFreeBytes)/(1024*1024*1024)),
				Detail:     "Free disk is below 5 GiB; worktree GC and Docker prune recommended.",
				Link:       "/admin/nodes",
				ObservedAt: n.LastHeartbeat,
			})
		}
		reaped := int64(0)
		if in.ReapedContainerCount != nil {
			reaped = in.ReapedContainerCount(n)
		}
		if reaped > 0 {
			items = append(items, AnomalyItem{
				Kind:       "node_resource_pressure",
				Severity:   AnomalySeverityWarn,
				Title:      fmt.Sprintf("Node %s reaped %d orphan/expired container(s)", n.NodeID, reaped),
				Detail:     "Container reaper cleaned up orphaned, dead, or TTL-expired sandboxes.",
				Link:       "/admin/nodes",
				ObservedAt: n.LastHeartbeat,
			})
		}
	}

	// 5. Orphaned Runs Spike (last 1h)
	if in.RecentOrphanedRuns > 0 {
		sev := AnomalySeverityWarn
		if in.RecentOrphanedRuns >= orphanCriticalCount {
			sev = AnomalySeverityCritical
		}
		items = append(items, AnomalyItem{
			Kind:       "orphan_runs_spike",
			Severity:   sev,
			Title:      fmt.Sprintf("%d run(s) marked ORPHANED in the last hour", in.RecentOrphanedRuns),
			Detail:     "Runs lost heartbeat contact with their assigned node.",
			Link:       "/admin/runs",
			ObservedAt: now,
		})
	}

	// Sort critical first, then by kind & title for deterministic output
	sevRank := func(s string) int {
		if s == AnomalySeverityCritical {
			return 0
		}
		return 1
	}
	sort.Slice(items, func(i, j int) bool {
		if sevRank(items[i].Severity) != sevRank(items[j].Severity) {
			return sevRank(items[i].Severity) < sevRank(items[j].Severity)
		}
		if items[i].Kind != items[j].Kind {
			return items[i].Kind < items[j].Kind
		}
		return items[i].Title < items[j].Title
	})

	overall := AnomalySeverityOK
	for _, it := range items {
		if it.Severity == AnomalySeverityCritical {
			overall = AnomalySeverityCritical
			break
		}
		if it.Severity == AnomalySeverityWarn {
			overall = AnomalySeverityWarn
		}
	}

	return AnomalyReport{
		Severity:    overall,
		Count:       len(items),
		Items:       items,
		EvaluatedAt: now,
	}
}
