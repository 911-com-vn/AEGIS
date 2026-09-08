package knowledge

import "testing"

func TestSymbolicBelowThreshold(t *testing.T) {
	reg := NewSymbolicRegistry()
	reg.Set("slow", 1.4)
	if EnableSymbolicCompression("slow", reg) {
		t.Error("1.4 should NOT enable (< 1.5)")
	}
}

func TestSymbolicAtThreshold(t *testing.T) {
	// 1.5 is the threshold but the spec uses STRICT greater-than; 1.5
	// itself does NOT enable. We use 1.51 (just above) to verify the
	// boundary behavior.
	reg := NewSymbolicRegistry()
	reg.Set("slow", 1.51)
	if !EnableSymbolicCompression("slow", reg) {
		t.Error("1.51 should enable (just above 1.5)")
	}
}

func TestSymbolicExactlyAtThresholdRejected(t *testing.T) {
	reg := NewSymbolicRegistry()
	reg.Set("slow", 1.5)
	if EnableSymbolicCompression("slow", reg) {
		t.Error("1.5 should NOT enable (strict > 1.5 per spec)")
	}
}

func TestSymbolicAboveThreshold(t *testing.T) {
	reg := NewSymbolicRegistry()
	reg.Set("slow", 2.0)
	if !EnableSymbolicCompression("slow", reg) {
		t.Error("2.0 should enable")
	}
}

func TestSymbolicUnknownLogType(t *testing.T) {
	reg := NewSymbolicRegistry()
	if EnableSymbolicCompression("missing", reg) {
		t.Error("unknown log type should not enable")
	}
}
