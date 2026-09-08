package gateway

import (
	"context"
	"testing"

	"github.com/aegis/aegis/internal/router"
)

// natsStub is a minimal NatsCancelClient used to verify emitRunCancel.
// Production wires *nats.Conn via WireNATSCancel; tests inject this stub
// to assert the correct subject is published.
type natsStub struct {
	subjects []string
	payloads [][]byte
}

func (s *natsStub) Publish(subject string, payload []byte) error {
	s.subjects = append(s.subjects, subject)
	s.payloads = append(s.payloads, payload)
	return nil
}

// TestEmitRunCancelPublishesCancelSubject exercises EmitRunCancelWith (the
// test seam in internal/router/approve.go) and asserts it publishes to
// the F7 NATS subject "aegis.v1.<ws>.run.cancel" with the run id as the
// payload — per F4 design D4 / F7 cancel contract.
func TestEmitRunCancelPublishesCancelSubject(t *testing.T) {
	s := &natsStub{}
	if err := router.EmitRunCancelWith(context.Background(), s, "ws_test", "run_001"); err != nil {
		t.Fatalf("EmitRunCancelWith: %v", err)
	}
	if len(s.subjects) != 1 {
		t.Fatalf("expected 1 publish, got %d", len(s.subjects))
	}
	want := "aegis.v1.ws_test.run.cancel"
	if s.subjects[0] != want {
		t.Errorf("subject: got %q want %q", s.subjects[0], want)
	}
	if len(s.payloads[0]) == 0 || string(s.payloads[0]) != "run_001" {
		t.Errorf("payload: got %q want %q", s.payloads[0], "run_001")
	}
}

// TestEmitRunCancelDevModeIsNoop verifies that a nil client (dev mode,
// before WireNATSCancel has run) makes EmitRunCancelWith a no-op rather
// than a nil-pointer panic.
func TestEmitRunCancelDevModeIsNoop(t *testing.T) {
	if err := router.EmitRunCancelWith(context.Background(), nil, "ws_test", "run_001"); err != nil {
		t.Errorf("nil client should be no-op, got: %v", err)
	}
}
