package gateway

import (
	"testing"

	"github.com/aegis/aegis/internal/metrics"
)

func TestMetricsRegister(t *testing.T) {
	reg := metrics.NewRegistry()
	reg.IncDispatch()
	reg.ObserveDispatchLatencySeconds(0.123)
	reg.IncApprovalRequest()
	got := reg.Gather()
	if got == nil {
		t.Fatal("Gather: nil")
	}
	// Verify at least one metric present (Prometheus text format)
	if len(got) == 0 {
		t.Error("Gather: empty")
	}
}
