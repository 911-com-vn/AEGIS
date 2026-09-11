package cluster

import (
	"sort"
	"strings"
)

// QueueStats is a queue depth snapshot for SlowQueueDepth (no Asynq type).
type QueueStats struct {
	Name    string
	Pending int
	Retry   int
}

// SlowQueueDepth sums Pending+Retry on queues named slow:*.
func SlowQueueDepth(stats []QueueStats) int {
	n := 0
	for _, s := range stats {
		if strings.HasPrefix(s.Name, "slow:") {
			n += s.Pending + s.Retry
		}
	}
	return n
}

// StandbySubject is the per-node NATS subject (F9.1 D6).
func StandbySubject(nodeID string) string {
	return "aegis.v1.cluster.node." + nodeID + ".standby"
}

// ApplyStandby sets Registry.Active from a Tick Signal treated as a
// *target* (not an increment). Empty Event is a no-op. Index 0 of the
// lexicographic online NodeID list is never deactivated.
func ApplyStandby(reg *Registry, sig Signal) {
	if reg == nil || sig.Event == "" {
		return
	}
	var ids []string
	for _, n := range reg.Online() {
		ids = append(ids, n.NodeID)
	}
	sort.Strings(ids)
	if len(ids) == 0 {
		return
	}
	want := 1
	if sig.Event == "wake" {
		want = 1 + sig.CountDelta
	}
	if want < 1 {
		want = 1
	}
	if want > len(ids) {
		want = len(ids)
	}
	for i, id := range ids {
		reg.SetActive(id, i < want)
	}
}
