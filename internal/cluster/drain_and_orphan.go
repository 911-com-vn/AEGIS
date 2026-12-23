package cluster

import (
	"sort"
	"strings"
	"sync"
	"time"
)

// DrainGate tracks nodes temporarily draining for CLI binary replacement
// (F17-Δ5 #4, mirroring OpenBot isReplacingCli).
type DrainGate struct {
	mu       sync.RWMutex
	draining map[string]string // nodeID -> reason
}

// NewDrainGate creates an empty drain gate.
func NewDrainGate() *DrainGate {
	return &DrainGate{draining: map[string]string{}}
}

// SetDraining marks or clears a node as draining (e.g. "cli_replace").
func (g *DrainGate) SetDraining(nodeID, reason string) {
	if g == nil || strings.TrimSpace(nodeID) == "" {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if reason == "" {
		delete(g.draining, nodeID)
		return
	}
	g.draining[nodeID] = reason
}

// IsDraining reports whether new dispatches must skip nodeID.
func (g *DrainGate) IsDraining(nodeID string) bool {
	if g == nil {
		return false
	}
	g.mu.RLock()
	defer g.mu.RUnlock()
	_, ok := g.draining[nodeID]
	return ok
}

// Reason returns the drain reason if active.
func (g *DrainGate) Reason(nodeID string) (string, bool) {
	if g == nil {
		return "", false
	}
	g.mu.RLock()
	defer g.mu.RUnlock()
	r, ok := g.draining[nodeID]
	return r, ok
}

// SweepOrphanedRuns marks QUEUED/RUNNING records that are absent from
// activeRunIDs and older than minAge as ORPHANED (F17-Δ5 #4, OpenBot
// isOrphanedDelivery boot recovery).
func SweepOrphanedRuns(store RunStore, activeRunIDs map[string]bool, minAge time.Duration, now time.Time) ([]string, error) {
	if store == nil {
		return nil, nil
	}
	if now.IsZero() {
		now = time.Now()
	}
	recs, err := store.ListAll()
	if err != nil {
		return nil, err
	}
	var orphaned []string
	for _, r := range recs {
		if Terminal(r.Status) {
			continue
		}
		if r.Status != RunQueued && r.Status != RunRunning {
			continue
		}
		if activeRunIDs != nil && activeRunIDs[r.RunID] {
			continue
		}
		ref := r.UpdatedAt
		if ref.IsZero() {
			ref = r.CreatedAt
		}
		if minAge > 0 && !ref.IsZero() && now.Sub(ref) < minAge {
			continue
		}
		rec := r
		rec.Status = RunOrphaned
		rec.UpdatedAt = now
		store.SetRecord(rec)
		orphaned = append(orphaned, r.RunID)
	}
	sort.Strings(orphaned)
	return orphaned, nil
}

// ApplyStandbyByLabel applies standby per engine:* label group so idle
// scaling never puts the sole node for an engine label to sleep.
func ApplyStandbyByLabel(reg *Registry, sig Signal) {
	if reg == nil || sig.Event == "" {
		return
	}
	groups := map[string][]string{}
	for _, n := range reg.Online() {
		key := "default"
		for _, l := range n.Labels {
			if strings.HasPrefix(l, "engine:") {
				key = l
				break
			}
		}
		groups[key] = append(groups[key], n.NodeID)
	}
	want := 1
	if sig.Event == "wake" {
		want = 1 + sig.CountDelta
	}
	if want < 1 {
		want = 1
	}
	for _, ids := range groups {
		sort.Strings(ids)
		limit := want
		if limit > len(ids) {
			limit = len(ids)
		}
		for i, id := range ids {
			reg.SetActive(id, i < limit)
		}
	}
}
