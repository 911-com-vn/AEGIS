package stream

import (
	"strings"
	"testing"
)

func TestReadFrameValidAndValueFreeMisfit(t *testing.T) {
	good := []byte(`{"event_id":"ev1","run_id":"run_1","seq":3,"type":"run.output.delta","delta":"hi"}`)
	pf, misfit := ReadFrame(good)
	if misfit != nil {
		t.Fatalf("unexpected misfit: %v", misfit)
	}
	if pf.RunID != "run_1" || pf.Seq != 3 || pf.Type != "run.output.delta" {
		t.Fatalf("unexpected frame: %+v", pf)
	}

	// Secret payload inside bad field must NEVER appear in Misfit.Error().
	bad := []byte(`{"type":"run.output.delta","run_id":"SUPER_SECRET_USER_DATA_123","seq":"NOT_A_NUMBER_XYZ"}`)
	_, misfit = ReadFrame(bad)
	if misfit == nil {
		t.Fatal("expected misfit")
	}
	msg := misfit.Error()
	if strings.Contains(msg, "NOT_A_NUMBER_XYZ") || strings.Contains(msg, "SUPER_SECRET_USER_DATA_123") {
		t.Fatalf("misfit leaked raw payload value: %s", msg)
	}
	if !strings.Contains(msg, "seq") || !strings.Contains(msg, "run.output.delta") {
		t.Fatalf("misfit missing event/field metadata: %s", msg)
	}

	// Missing required run_id
	_, misfit = ReadFrame([]byte(`{"type":"run.started"}`))
	if misfit == nil || len(misfit.Fields) != 1 || misfit.Fields[0] != "run_id" {
		t.Fatalf("expected missing run_id misfit, got %+v", misfit)
	}
}
