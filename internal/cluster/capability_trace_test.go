package cluster

import "testing"

func TestCapabilityFallbackTracerOnce(t *testing.T) {
	tr := NewCapabilityFallbackTracer()
	if !tr.ShouldLog("n1", "steering") {
		t.Fatal("first log must be emitted")
	}
	if tr.ShouldLog("n1", "steering") {
		t.Fatal("duplicate log must be suppressed")
	}
	if !tr.ShouldLog("n2", "steering") {
		t.Fatal("different launch nonce must log once")
	}
}
