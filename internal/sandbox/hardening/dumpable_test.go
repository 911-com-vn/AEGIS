package hardening

import "testing"

func TestDisableDumpableRunsCleanly(t *testing.T) {
	if err := DisableDumpable(); err != nil {
		t.Fatalf("DisableDumpable failed: %v", err)
	}
}
