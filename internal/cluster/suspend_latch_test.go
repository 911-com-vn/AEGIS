package cluster

import (
	"context"
	"errors"
	"testing"
)

func TestSuspendLatchAdmissionWinsOverSave(t *testing.T) {
	var latch SuspendLatch
	cancelled := false
	cancel := func() { cancelled = true }

	if err := latch.Begin(func() (bool, error) { return false, nil }, cancel); err != nil {
		t.Fatalf("begin failed: %v", err)
	}
	// Concurrent job admission cancels the save and invalidates seal.
	done, err := latch.Admit()
	if err != nil {
		t.Fatalf("admit failed: %v", err)
	}
	if !cancelled {
		t.Fatal("expected in-flight save to be cancelled by admission")
	}
	if latch.Seal() {
		t.Fatal("expected seal to fail after admission invalidated save")
	}
	done()
	done() // idempotent

	// Now idle save can begin and seal cleanly.
	_, c2 := context.WithCancel(context.Background())
	if err := latch.Begin(nil, c2); err != nil {
		t.Fatalf("second begin failed: %v", err)
	}
	if !latch.Seal() {
		t.Fatal("expected seal to succeed when idle")
	}
	if _, err := latch.Admit(); !errors.Is(err, ErrSandboxSuspending) {
		t.Fatalf("expected ErrSandboxSuspending while fenced, got %v", err)
	}
	latch.Reopen()
	done2, err := latch.Admit()
	if err != nil {
		t.Fatalf("expected admit to succeed after reopen, got %v", err)
	}
	done2()
}
