package router

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/cluster"
	"github.com/gofiber/fiber/v3"
)

func TestBlueGreenHandoffAndDrainWaves(t *testing.T) {
	if ok, reason := CanStartBlueGreenHandoff(HandoffCheckInput{OldSlotReady: true, CPUStealPercent: 12.5, CPUCores: 4, LoadAvg1m: 1}); ok || reason != "cpu_steal_too_high" {
		t.Fatalf("expected cpu_steal_too_high, got %v %q", ok, reason)
	}
	if ok, _ := CanStartBlueGreenHandoff(HandoffCheckInput{OldSlotReady: true, CPUStealPercent: 3.0, CPUCores: 4, LoadAvg1m: 2}); !ok {
		t.Fatal("expected handoff allowed")
	}
	waveSize, waves := ComputeDrainWaves(100, 10)
	if waveSize != 10 || waves != 10 {
		t.Fatalf("got waveSize=%d waves=%d", waveSize, waves)
	}
	bigSize, bigWaves := ComputeDrainWaves(20000, 10)
	if bigWaves > MaxIngressDrainDurationSec || bigSize <= 10 {
		t.Fatalf("expected capped duration, got size=%d waves=%d", bigSize, bigWaves)
	}
}

func TestTunnelRefusesConnectionsWhileDraining(t *testing.T) {
	DefaultDrainController.Reset()
	t.Cleanup(func() { DefaultDrainController.Reset() })

	app := fiber.New()
	RegisterTunnelRoute(app, cluster.NewRegistry(), "tok_secret", false, nil)

	DefaultDrainController.Start("gateway_shutdown", time.Now().UTC())
	req := httptest.NewRequest(http.MethodGet, "/aegis/v1/tunnel", nil)
	req.Header.Set("Authorization", "Bearer tok_secret")
	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("app.Test: %v", err)
	}
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503 while draining", resp.StatusCode)
	}
}
