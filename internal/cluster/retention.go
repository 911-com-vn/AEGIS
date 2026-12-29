package cluster

import "time"

// F17-Δ13 #164: Retention policy planner for webhook history, snapshots, and events.

type RetentionRule struct {
	Table string        `json:"table"`
	TTL   time.Duration `json:"ttl"`
}

var DefaultRetentionRules = []RetentionRule{
	{Table: "webhook_call_history", TTL: 30 * 24 * time.Hour},
	{Table: "non_secret_state_snapshots", TTL: 7 * 24 * time.Hour},
	{Table: "node_machine_metrics", TTL: 14 * 24 * time.Hour},
	{Table: "tool_results", TTL: 7 * 24 * time.Hour},
	{Table: "run_events", TTL: 7 * 24 * time.Hour},
}

func CutoffForRule(r RetentionRule, now time.Time) time.Time {
	return now.UTC().Add(-r.TTL)
}
