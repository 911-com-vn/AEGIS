package main

import (
	"context"
	"log"
	"sync"
	"time"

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
	again := cancelRetry{due: map[string]time.Time{}}
	gateway.SetCancelledRunActiveHandler(func(ctx context.Context, workspaceID, runID string) {
		if !again.take(runID, time.Now()) {
			return
		}
		log.Printf("aegis-gateway: run %s still works after its cancel, sending it again", runID)
		if err := router.ResendRunCancel(ctx, workspaceID, runID); err != nil {
			log.Printf("aegis-gateway: run.cancel for %s failed: %v", runID, err)
		}
	})
}

const (
	// cancelGrace is how long a cancelled run may still report: stopping an
	// agent takes a moment, and its last output is still on the way.
	cancelGrace      = 15 * time.Second
	cancelRetryEvery = 30 * time.Second
	// cancelRetryForget drops runs that went silent.
	cancelRetryForget = time.Hour
)

// cancelRetry decides when to repeat the cancel of a run that goes on working.
type cancelRetry struct {
	mu  sync.Mutex
	due map[string]time.Time
}

// take is called for each event of a cancelled run and reports whether its
// cancel should be sent again now.
func (r *cancelRetry) take(runID string, now time.Time) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	due, ok := r.due[runID]
	if !ok || now.Sub(due) > cancelRetryForget {
		for id, t := range r.due {
			if now.Sub(t) > cancelRetryForget {
				delete(r.due, id)
			}
		}
		r.due[runID] = now.Add(cancelGrace)
		return false
	}
	if now.Before(due) {
		return false
	}
	r.due[runID] = now.Add(cancelRetryEvery)
	return true
}
