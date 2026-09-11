package cluster

import (
	"context"
	"errors"
)

// Dispatcher picks the next node to receive a task.
type Dispatcher struct {
	reg *Registry
}

func NewDispatcher(reg *Registry) *Dispatcher { return &Dispatcher{reg: reg} }

// PickNode returns the NodeID of the least-loaded online node.
// Returns ErrNoNodesAvailable if none qualify.
var ErrNoNodesAvailable = errors.New("no online nodes")

func (d *Dispatcher) PickNode(_ context.Context) (string, error) {
	best := ""
	bestLoad := -1
	for _, s := range d.reg.Online() {
		if !s.Active {
			continue
		}
		if bestLoad < 0 || s.ActiveLoad < bestLoad {
			bestLoad = s.ActiveLoad
			best = s.NodeID
		}
	}
	if best == "" {
		return "", ErrNoNodesAvailable
	}
	return best, nil
}
