package main

import (
	"context"
	"log"

	"github.com/aegis/aegis/cmd/gateway"
	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/cluster"
	"github.com/aegis/aegis/internal/router"
)

// wireRunCancelCascade stops the runs below a cancelled run, whether the gateway
// cancelled it or a node did by itself (its loop guard, for example).
func wireRunCancelCascade(runs cluster.RunStore, ledger audit.Ledger) {
	router.WireRunCancelCascade(runs, ledger)
	gateway.SetRunCancelledHandler(func(ctx context.Context, runID string) {
		if err := router.StopChildRuns(ctx, runID); err != nil {
			log.Printf("aegis-gateway: runs below %s not all cancelled: %v", runID, err)
		}
	})
}
