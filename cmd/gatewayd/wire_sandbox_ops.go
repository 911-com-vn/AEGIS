package main

import (
	"log"
	"os"
	"path/filepath"

	"github.com/aegis/aegis/internal/cluster"
	"github.com/aegis/aegis/internal/router"
	"github.com/aegis/aegis/internal/sandbox/hardening"
	"github.com/aegis/aegis/internal/sandbox/snapshot"
	"github.com/gofiber/fiber/v3"
)

// registerSandboxOps mounts DF-02/DF-03/DF-04/DF-05 runtime endpoints cleanly
// without bloating cmd/gatewayd/main.go.
func registerSandboxOps(api fiber.Router) {
	if os.Getenv("AEGIS_DISABLE_DUMPABLE") == "1" {
		if err := hardening.DisableDumpable(); err != nil {
			log.Printf("gatewayd: DF-02 DisableDumpable failed: %v", err)
		}
	}
	tunDir := os.Getenv("AEGIS_JOB_TUNNEL_DIR")
	if tunDir == "" {
		tunDir = filepath.Join("data", "job-tunnels")
	}
	snapRoot := os.Getenv("AEGIS_SNAPSHOT_ROOT")
	if snapRoot == "" {
		snapRoot = filepath.Join("data", "sandbox-home")
	}
	router.RegisterSandboxOpsRoutes(api, router.SandboxOpsDeps{
		Tunnels:      router.NewJobTunnelManager(tunDir),
		Latch:        &cluster.SuspendLatch{},
		Snapshots:    &snapshot.Manager{},
		SnapshotRoot: snapRoot,
	})
}
