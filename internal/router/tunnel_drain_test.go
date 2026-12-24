package router

import "testing"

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
