package cluster

import "sync"

// F17-Δ8 #57: Trace missing daemon capability exactly once per
// (launchNonce, capability) so logs never spam on older nodes (Orca
// `provider-relay-capability-fallback.ts`).

type CapabilityFallbackTracer struct {
	mu   sync.Mutex
	seen map[string]bool
}

func NewCapabilityFallbackTracer() *CapabilityFallbackTracer {
	return &CapabilityFallbackTracer{seen: map[string]bool{}}
}

func (t *CapabilityFallbackTracer) ShouldLog(launchNonce, capability string) bool {
	key := launchNonce + ":" + capability
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.seen[key] {
		return false
	}
	t.seen[key] = true
	return true
}
