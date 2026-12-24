package cluster

import (
	"testing"
	"time"
)

func TestWavesCDESystemCluster(t *testing.T) {
	fb := NewFenceBroker()
	t1 := fb.Acquire("n1", "gw1")
	t2 := fb.Acquire("n1", "gw2")
	if fb.Accept("n1", t1.Token) || !fb.Accept("n1", t2.Token) {
		t.Fatal("monotonic fence violation")
	}

	if !CutoffForRule(DefaultRetentionRules[0], time.Now()).Before(time.Now()) {
		t.Fatal("cutoff must precede now")
	}
	if !ShouldWakeForEvent(true, true) || ShouldWakeForEvent(true, false) {
		t.Fatal("wake gate mismatch")
	}

	rc := NewRouteCache()
	rc.Set("n1", "gw2")
	if g, ok := rc.Get("n1"); !ok || g != "gw2" {
		t.Fatalf("route cache mismatch: %q %v", g, ok)
	}

	if diffs := DiffTruthSets(map[string]string{"a": "1"}, map[string]string{"a": "2"}); len(diffs) != 1 {
		t.Fatalf("expected 1 diff, got %v", diffs)
	}

	idx := NewAttachmentOwnerIndex()
	idx.Add("r1", "/tmp/a")
	if got := idx.RemoveRun("r1"); len(got) != 1 {
		t.Fatalf("expected 1 attachment, got %v", got)
	}

	dq := NewDeferredIndexQueue()
	dq.Enqueue("d1")
	if len(dq.Drain()) != 1 || len(dq.Drain()) != 0 {
		t.Fatal("deferred queue drain mismatch")
	}
}
