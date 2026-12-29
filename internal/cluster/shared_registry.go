package cluster

import (
	"slices"
	"time"
)

// A node keeps one tunnel, to one gateway, but every gateway may send it runs:
// they travel over NATS. So the gateways tell each other what they hear from
// their nodes (cmd/gatewayd/wire_shared_nodes.go).

// Local returns the nodes whose tunnel is or was last on this gateway.
func (r *Registry) Local() []NodeStatus {
	r.mu.RLock()
	defer r.mu.RUnlock()
	var out []NodeStatus
	for _, s := range r.nodes {
		if s.Gateway == "" {
			s.Labels, s.Models = slices.Clone(s.Labels), slices.Clone(s.Models)
			out = append(out, s)
		}
	}
	return out
}

// Merge takes over what another gateway knows of a node, unless the node is
// connected here.
func (r *Registry) Merge(s NodeStatus) {
	r.mu.Lock()
	defer r.mu.Unlock()
	here, ok := r.nodes[s.NodeID]
	if ok && here.Gateway == "" && (here.Online || here.LastHeartbeat.After(s.LastHeartbeat)) {
		return
	}
	r.nodes[s.NodeID] = s
}

// OnActive has fn told when a node goes on or off standby. Call it before the
// registry is used.
func (r *Registry) OnActive(fn func(nodeID string, active bool)) { r.onActive = fn }

// MergeActive is SetActive for what another gateway decided.
func (r *Registry) MergeActive(nodeID string, active bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if s, ok := r.nodes[nodeID]; ok {
		s.Active = active
		r.nodes[nodeID] = s
	}
}

// heardHere notes that the tunnel of a node is on this gateway.
func heardHere(s *NodeStatus, now time.Time) {
	s.Online, s.LastHeartbeat, s.Gateway = true, now, ""
}
