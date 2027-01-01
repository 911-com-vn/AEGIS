package main

import (
	"context"
	"log"
	"time"

	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/cluster"
	"github.com/aegis/aegis/internal/router"
	"github.com/gofiber/fiber/v3"
)

// registerBurstProvisioner initializes the opt-in Cloud Burst Provisioner
// (Fly.io Machines, etc.), mounts GET /api/v1/system/burst and
// POST /api/v1/system/burst/drain, and runs background scale-up + orphan reaper loops.
func registerBurstProvisioner(
	ctx context.Context,
	api fiber.Router,
	reg *cluster.Registry,
	ledger audit.Ledger,
	queueDepthFn func() int,
) *cluster.BurstController {
	cfg := cluster.BurstConfigFromEnv()
	var prov cluster.BurstProvider
	switch cfg.Provider {
	case "fly":
		p, err := cluster.NewFlyMachinesProviderFromEnv()
		if err != nil {
			log.Printf("gatewayd: cloud burst provider=fly disabled: %v", err)
		} else {
			prov = p
		}
	case "daytona":
		p, err := cluster.NewDaytonaProviderFromEnv()
		if err != nil {
			log.Printf("gatewayd: cloud burst provider=daytona disabled: %v", err)
		} else {
			prov = p
		}
	case "", "none":
		// Opt-in disabled by default
	default:
		log.Printf("gatewayd: unknown AEGIS_BURST_PROVIDER=%q; cloud burst disabled", cfg.Provider)
	}

	ctrl := cluster.NewBurstController(prov, cfg).WithAuditHook(func(action, nodeID, outcome string) {
		if ledger == nil {
			return
		}
		actCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, _ = ledger.Append(actCtx, audit.Event{
			WorkspaceID: "ws_default",
			PrincipalID: "system:burst_provisioner",
			Action:      action,
			Command:     nodeID,
			Outcome:     outcome,
			OccurredAt:  time.Now().UTC(),
		})
	})

	router.RegisterBurstRoutes(api, ctrl)
	if !ctrl.Enabled() {
		return ctrl
	}

	log.Printf("gatewayd: cloud burst provisioner enabled (provider=%s, region=%s, max_machines=%d, queue_threshold=%d)",
		prov.Name(), cfg.Region, cfg.MaxMachines, cfg.QueueThreshold)

	go func() {
		evalTicker := time.NewTicker(15 * time.Second)
		reapTicker := time.NewTicker(2 * time.Minute)
		defer evalTicker.Stop()
		defer reapTicker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-evalTicker.C:
				if reg == nil || queueDepthFn == nil {
					continue
				}
				eCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
				_, _ = ctrl.Evaluate(eCtx, queueDepthFn(), reg.Online(), now.UTC())
				cancel()
			case now := <-reapTicker.C:
				if reg == nil {
					continue
				}
				rCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
				_, _ = ctrl.ReapOrphans(rCtx, reg.Online(), now.UTC())
				cancel()
			}
		}
	}()

	return ctrl
}
