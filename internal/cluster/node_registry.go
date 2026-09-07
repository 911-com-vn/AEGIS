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
