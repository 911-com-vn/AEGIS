// Package cluster tracks node presence and dispatches tasks.
package cluster

import (
	"sync"
	"time"
)

// NodeStatus describes a node's current state.
type NodeStatus struct {
	NodeID       string    `json:"node_id"`
	Online       bool      `json:"online"`
	ActiveLoad   int       `json:"active_load"` // active tasks
	LastHeartbeat time.Time `json:"last_heartbeat"`
	Workspaces   []string  `json:"workspaces,omitempty"` // node's workspaces
	Active       bool      `json:"active"`               // F9.1 standby; false = do not dispatch
}

// RunPlacement tracks which run is on which node. A run whose node
// goes offline while the run is still active becomes "orphaned" (the
// P2-F2-T3 emission). The placement is removed from the index when
// the run reaches a terminal state (F2 already does this on the
// node's run completion webhook).
type RunPlacement struct {
	RunID    string    `json:"run_id"`
	NodeID   string    `json:"node_id"`
	StartedAt time.Time `json:"started_at"`
}

// Registry is a thread-safe in-memory node table.
type Registry struct {
	mu    sync.RWMutex
	nodes map[string]NodeStatus
}

func NewRegistry() *Registry {
	return &Registry{nodes: map[string]NodeStatus{}}
}

// Upsert inserts or updates a node's status.
func (r *Registry) Upsert(s NodeStatus) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.nodes[s.NodeID] = s
}

// Register marks a node online. New nodes start Active=true; existing
// nodes keep their Active flag.
func (r *Registry) Register(nodeID string, now time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	s, ok := r.nodes[nodeID]
	if !ok {
		r.nodes[nodeID] = NodeStatus{NodeID: nodeID, Online: true, Active: true, LastHeartbeat: now}
		return
	}
	s.Online = true
	s.LastHeartbeat = now
	r.nodes[nodeID] = s
}

// TouchHeartbeat refreshes Online + LastHeartbeat without changing Active.
func (r *Registry) TouchHeartbeat(nodeID string, now time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	s, ok := r.nodes[nodeID]
	if !ok {
		return
	}
	s.Online = true
	s.LastHeartbeat = now
	r.nodes[nodeID] = s
}

// SetActive is the only production writer of Active. Unknown nodes are a no-op.
func (r *Registry) SetActive(nodeID string, active bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	s, ok := r.nodes[nodeID]
	if !ok {
		return
	}
	s.Active = active
	r.nodes[nodeID] = s
}

// SetOffline marks the node offline without touching Active.
func (r *Registry) SetOffline(nodeID string, now time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	s, ok := r.nodes[nodeID]
	if !ok {
		return
	}
	s.Online = false
	s.LastHeartbeat = now
	r.nodes[nodeID] = s
}

// Get returns a copy of the node status.
func (r *Registry) Get(nodeID string) (NodeStatus, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	s, ok := r.nodes[nodeID]
	return s, ok
}

// Online returns all currently-online nodes.
func (r *Registry) Online() []NodeStatus {
	r.mu.RLock()
	defer r.mu.RUnlock()
	var out []NodeStatus
	for _, s := range r.nodes {
		if s.Online {
			out = append(out, s)
		}
	}
	return out
}

// RunIndex is a thread-safe map of run_id → placement.
type RunIndex struct {
	mu sync.RWMutex
	runs map[string]RunPlacement
}

func NewRunIndex() *RunIndex {
	return &RunIndex{runs: map[string]RunPlacement{}}
}

// Put records a placement. Idempotent: re-issuing the same run_id
// overwrites the prior placement (e.g. a node migration).
func (i *RunIndex) Put(p RunPlacement) {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.runs[p.RunID] = p
}

// Remove drops a run from the index. Idempotent: removing a non-existent
// run is a no-op (the run already completed and the index was cleared
// at completion time).
func (i *RunIndex) Remove(runID string) {
	i.mu.Lock()
	defer i.mu.Unlock()
	delete(i.runs, runID)
}

// Get returns the current placement for run_id.
func (i *RunIndex) Get(runID string) (RunPlacement, bool) {
	i.mu.RLock()
	defer i.mu.RUnlock()
	p, ok := i.runs[runID]
	return p, ok
}

// All returns every active placement (snapshot copy).
func (i *RunIndex) All() []RunPlacement {
	i.mu.RLock()
	defer i.mu.RUnlock()
	out := make([]RunPlacement, 0, len(i.runs))
	for _, p := range i.runs {
		out = append(out, p)
	}
	return out
}

// SweepOrphans finds runs whose node is currently offline and returns
// them as candidates for `run.orphaned` emission. The Registry's
// SweepOffline is invoked as part of the check; the returned placements
// are removed from the RunIndex as a side effect (caller emits
// run.orphaned and re-queues the run for a healthy node).
//
// P2-F2-T3: this is the testable seam for the F0-F11 review item
// "T3 run.orphaned unimplemented". Production wires a periodic
// goroutine around this call; the test calls it directly.
func (i *RunIndex) SweepOrphans(reg *Registry, heartbeatAge time.Duration, now time.Time) []RunPlacement {
	offline := map[string]bool{}
	reg.mu.RLock()
	for id, n := range reg.nodes {
		if !n.Online && now.Sub(n.LastHeartbeat) >= heartbeatAge {
			offline[id] = true
		}
	}
	reg.mu.RUnlock()

	i.mu.Lock()
	defer i.mu.Unlock()
	var orphans []RunPlacement
	for id, p := range i.runs {
		if offline[p.NodeID] {
			orphans = append(orphans, p)
			delete(i.runs, id)
		}
	}
	return orphans
}

// SweepOffline marks nodes as offline if their last heartbeat is older
// than `timeout`. Returns the IDs of nodes that transitioned.
func (r *Registry) SweepOffline(timeout time.Duration) []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var changed []string
	cutoff := time.Now().Add(-timeout)
	for id, s := range r.nodes {
		if s.Online && s.LastHeartbeat.Before(cutoff) {
			s.Online = false
			r.nodes[id] = s
			changed = append(changed, id)
		}
	}
	return changed
}
