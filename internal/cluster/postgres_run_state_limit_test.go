package cluster

import "testing"

func TestRunListAllLimitBoundsAndEnvOverride(t *testing.T) {
	t.Setenv("AEGIS_RUN_LIST_MAX", "")
	if got := runListAllLimit(); got != defaultRunListAllLimit {
		t.Fatalf("expected default %d, got %d", defaultRunListAllLimit, got)
	}
	t.Setenv("AEGIS_RUN_LIST_MAX", "500")
	if got := runListAllLimit(); got != 500 {
		t.Fatalf("expected env override 500, got %d", got)
	}
	t.Setenv("AEGIS_RUN_LIST_MAX", "999999")
	if got := runListAllLimit(); got != maxRunListAllLimit {
		t.Fatalf("expected clamp to %d, got %d", maxRunListAllLimit, got)
	}
	t.Setenv("AEGIS_RUN_LIST_MAX", "-10")
	if got := runListAllLimit(); got != defaultRunListAllLimit {
		t.Fatalf("expected fallback to %d on negative value, got %d", defaultRunListAllLimit, got)
	}
}
