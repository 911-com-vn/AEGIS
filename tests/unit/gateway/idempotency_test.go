package gateway

import (
	"testing"
	"time"

	"github.com/aegis/aegis/internal/idempotency"
)

func TestIdempotencyPutGet(t *testing.T) {
	store := idempotency.NewInMemoryStore(24 * time.Hour)
	runID, err := store.Put("ws_x", "key_abc", "run_xyz")
	if err != nil {
		t.Fatal(err)
	}
	if runID != "run_xyz" {
		t.Errorf("Put: got %q want run_xyz", runID)
	}
	got, ok := store.Get("ws_x", "key_abc")
	if !ok {
		t.Fatal("Get: not found")
	}
	if got != "run_xyz" {
		t.Errorf("Get: got %q want run_xyz", got)
	}
}

func TestIdempotencyDuplicate(t *testing.T) {
	store := idempotency.NewInMemoryStore(24 * time.Hour)
	if _, err := store.Put("ws_x", "key_dup", "run_first"); err != nil {
		t.Fatal(err)
	}
	// Second Put with same (ws, key) but different runID must return run_first.
	got, err := store.Put("ws_x", "key_dup", "run_second")
	if err != nil {
		t.Fatal(err)
	}
	if got != "run_first" {
		t.Errorf("duplicate Put: got %q want run_first", got)
	}
}

func TestIdempotencyExpiry(t *testing.T) {
	store := idempotency.NewInMemoryStore(10 * time.Millisecond)
	if _, err := store.Put("ws_x", "key_exp", "run_old"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)
	_, ok := store.Get("ws_x", "key_exp")
	if ok {
		t.Error("expired entry should not be retrievable")
	}
	// After expiry, Put should accept new runID.
	got, err := store.Put("ws_x", "key_exp", "run_new")
	if err != nil {
		t.Fatal(err)
	}
	if got != "run_new" {
		t.Errorf("post-expiry Put: got %q want run_new", got)
	}
}
