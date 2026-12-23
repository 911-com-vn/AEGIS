package router

import (
	"errors"
	"testing"
	"time"
)

func TestOAuthRelayOneTimeFlowAndExpiry(t *testing.T) {
	b := NewOAuthRelayBroker(2 * time.Minute)
	now := time.Now()

	s, err := b.Create("node_agy_01", "agy", now)
	if err != nil || s.State == "" {
		t.Fatalf("create: %v", err)
	}
	if _, err := b.Complete(s.State, "code_abc", "", now.Add(10*time.Second)); err != nil {
		t.Fatalf("complete: %v", err)
	}
	// Replay must fail.
	if _, err := b.Complete(s.State, "code_replay", "", now.Add(11*time.Second)); !errors.Is(err, ErrRelayUsed) {
		t.Fatalf("expected ErrRelayUsed, got %v", err)
	}
	got, err := b.Consume(s.State, now.Add(12*time.Second))
	if err != nil || got.Code != "code_abc" {
		t.Fatalf("consume: %+v err=%v", got, err)
	}
	// Consumed once -> removed.
	if _, err := b.Consume(s.State, now.Add(13*time.Second)); !errors.Is(err, ErrRelayNotFound) {
		t.Fatalf("expected ErrRelayNotFound, got %v", err)
	}

	s2, _ := b.Create("node_mcp", "github", now)
	if _, err := b.Complete(s2.State, "x", "", now.Add(3*time.Minute)); !errors.Is(err, ErrRelayExpired) {
		t.Fatalf("expected ErrRelayExpired, got %v", err)
	}
}
