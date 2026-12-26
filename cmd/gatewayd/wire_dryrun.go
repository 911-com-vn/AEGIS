package main

import (
	"context"

	"github.com/aegis/aegis/internal/cluster"
	"github.com/aegis/aegis/internal/factory/definition"
	"github.com/aegis/aegis/internal/factory/plan"
	"github.com/aegis/aegis/internal/factory/worker"
	"github.com/aegis/aegis/internal/queue"
	"github.com/aegis/aegis/internal/router"
)

type factoryPlanner struct {
	workers *worker.Service
	nodes   *cluster.Dispatcher
}

// newFactoryPlanner returns nil without a worker service, which leaves the dry
// run route unmounted.
func newFactoryPlanner(workers *worker.Service, reg *cluster.Registry) router.FactoryPlanner {
	if workers == nil {
		return nil
	}
	return factoryPlanner{workers: workers, nodes: cluster.NewDispatcher(reg)}
}

func (p factoryPlanner) DryRun(ctx context.Context, snap definition.Snapshot) (plan.Plan, error) {
	return plan.Build(ctx, snap, p.workers, func(labels []string, engine, isolation string) error {
		wanted, err := queue.NodeSelector(labels, isolation)
		if err != nil {
			return err
		}
		_, err = p.nodes.PickNodeForEngine(ctx, wanted, engine)
		return err
	})
}
