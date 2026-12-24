package cluster

import "sync"

// F17-Δ14 #152, #153, #155, #156, #157: Distributed relay, wake gate,
// node->gateway route cache, multi-slot metrics selection, and shadow diff.

// #152: Relay edge/ingress topology descriptor.
type RelayEndpoint struct {
	Role string `json:"role"` // edge | ingress | core
	Addr string `json:"addr"`
}

// #153: Connector wake gate (only wakes sleeping VM on real inbound event).
func ShouldWakeForEvent(vmAsleep, eventVerified bool) bool {
	return vmAsleep && eventVerified
}

// #155: Hot-path nodeID -> gatewayID route cache.
type RouteCache struct {
	mu     sync.RWMutex
	routes map[string]string
}

func NewRouteCache() *RouteCache { return &RouteCache{routes: map[string]string{}} }
func (c *RouteCache) Set(nodeID, gwID string) {
	c.mu.Lock()
	c.routes[nodeID] = gwID
	c.mu.Unlock()
}
func (c *RouteCache) Get(nodeID string) (string, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	v, ok := c.routes[nodeID]
	return v, ok
}

// #156: Pick first healthy metrics URL across blue/green slots.
func FirstHealthyMetricsSlot(urls []string, healthy func(string) bool) string {
	for _, u := range urls {
		if healthy(u) {
			return u
		}
	}
	return ""
}

// #157: Shadow truth diff helper (logs mismatch count before cutover).
func DiffTruthSets(primary, shadow map[string]string) []string {
	var diffs []string
	for k, v := range primary {
		if shadow[k] != v {
			diffs = append(diffs, k)
		}
	}
	for k := range shadow {
		if _, ok := primary[k]; !ok {
			diffs = append(diffs, k)
		}
	}
	return diffs
}
