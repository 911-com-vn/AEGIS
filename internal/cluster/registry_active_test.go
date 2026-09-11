package cluster

import (
	"testing"
	"time"
)

func TestTouchHeartbeatPreservesActive(t *testing.T) {
	r := NewRegistry()
	r.Register("node_a", time.Now())
	r.SetActive("node_a", false)
	r.TouchHeartbeat("node_a", time.Now())
	s, ok := r.Get("node_a")
	if !ok || s.Active {
		t.Fatalf("Active clobbered: %+v ok=%v", s, ok)
	}
	if !s.Online {
		t.Fatal("should stay online")
	}
}
