package cluster

import "sync"

// F17-Δ13 #151: Relay Fence Broker issues monotonic fence tokens per node
// to prevent split-brain when two gateways contend for the same node.

type FenceToken struct {
	NodeID    string `json:"node_id"`
	GatewayID string `json:"gateway_id"`
	Token     uint64 `json:"token"`
}

type FenceBroker struct {
	mu     sync.Mutex
	fences map[string]FenceToken
}

func NewFenceBroker() *FenceBroker {
	return &FenceBroker{fences: map[string]FenceToken{}}
}

func (b *FenceBroker) Acquire(nodeID, gatewayID string) FenceToken {
	b.mu.Lock()
	defer b.mu.Unlock()
	next := FenceToken{NodeID: nodeID, GatewayID: gatewayID, Token: b.fences[nodeID].Token + 1}
	b.fences[nodeID] = next
	return next
}

func (b *FenceBroker) Accept(nodeID string, token uint64) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	cur, ok := b.fences[nodeID]
	return !ok || token >= cur.Token
}
