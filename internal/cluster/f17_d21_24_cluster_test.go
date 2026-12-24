package cluster

import (
	"testing"
	"time"
)

func TestWavesKToNClusterHelpers(t *testing.T) {
	snap := WrapSnapshotChecksum([]byte("hello"))
	if !VerifySnapshotChecksum(snap) {
		t.Fatal("expected checksum valid")
	}
	fence := NewClosedRunWriteFence()
	if !fence.AllowWrite("r1") {
		t.Fatal("expected open")
	}
	fence.Close("r1")
	if fence.AllowWrite("r1") {
		t.Fatal("expected fenced")
	}
	if err := ValidateWriteScope([]string{"status"}, map[string]bool{"status": true}); err != nil {
		t.Fatal(err)
	}
	if err := ValidateWriteScope([]string{"admin"}, map[string]bool{"status": true}); err == nil {
		t.Fatal("expected scope error")
	}
	if got := ResolveExecutionHost([]string{"docker"}); got != "docker" {
		t.Fatalf("expected docker, got %s", got)
	}
	var quit QuitCoordinator
	if !quit.Begin() || quit.Begin() {
		t.Fatal("expected single-flight quit")
	}
	idem := NewIdempotencyStore()
	now := time.Now()
	if !idem.Claim("k1", now, time.Minute) || idem.Claim("k1", now.Add(time.Second), time.Minute) {
		t.Fatal("expected idempotency dedupe")
	}
	if HostQualifiedKey("h1", "/a") != "h1::/a" {
		t.Fatal("unexpected host qualified key")
	}
	if !ShouldShedLoad(CapacityReport{QueueDepth: 20}, 90, 10) {
		t.Fatal("expected load shed")
	}
	if SuggestStructuredTitle("one two three four five", 10) == "" {
		t.Fatal("expected title")
	}
	if ClassifyEmailError("535 auth failed") != "auth_failed" {
		t.Fatal("expected auth_failed")
	}
}
