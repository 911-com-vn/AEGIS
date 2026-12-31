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

func (d *Dispatcher) PickNode(ctx context.Context) (string, error) {
	id, err := d.PickNodeExcept(ctx, nil, "", nil)
	if err != nil {
		return "", ErrNoNodesAvailable
	}
	return id, nil
}
