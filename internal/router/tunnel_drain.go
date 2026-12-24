package router

import "time"

// F17-Δ6 #33 & #34: Blue/Green WebSocket handoff guard and wave-paced drain
// (adapted from OpenBot `docs/architecture/signal-restart.md`).

const (
	WSCloseServiceRestart      = 1012
	DefaultIngressDrainPerSec  = 10
	DefaultHostDrainWindow     = 90 * time.Second
	DefaultMaxCPUStealPercent  = 10.0
	MaxIngressDrainDurationSec = 900
)

type HandoffCheckInput struct {
	OldSlotReady      bool
	NewSlotRunning    bool
	CPUStealPercent   float64
	LoadAvg1m         float64
	CPUCores          int
	IgnoreLoadGuard   bool
}

func CanStartBlueGreenHandoff(in HandoffCheckInput) (bool, string) {
	if !in.OldSlotReady {
		return false, "old_slot_not_ready"
	}
	if in.NewSlotRunning {
		return false, "both_slots_already_running"
	}
	if in.IgnoreLoadGuard {
		return true, "override"
	}
	if in.CPUStealPercent > DefaultMaxCPUStealPercent {
		return false, "cpu_steal_too_high"
	}
	if in.CPUCores > 0 && in.LoadAvg1m > float64(in.CPUCores) {
		return false, "load_exceeds_cores"
	}
	return true, "ok"
}

// ComputeDrainWaves splits `totalSockets` into balanced waves so a restart
// never creates a reconnect storm against Postgres/Redis.
func ComputeDrainWaves(totalSockets, perSecond int) (waveSize int, waves int) {
	if totalSockets <= 0 {
		return 0, 0
	}
	if perSecond <= 0 {
		perSecond = DefaultIngressDrainPerSec
	}
	waveSize = perSecond
	if totalSockets/waveSize > MaxIngressDrainDurationSec {
		waveSize = (totalSockets + MaxIngressDrainDurationSec - 1) / MaxIngressDrainDurationSec
	}
	waves = (totalSockets + waveSize - 1) / waveSize
	return waveSize, waves
}
