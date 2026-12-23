package approval

import (
	"testing"
	"time"
)

func TestCardStateStoreReconnect(t *testing.T) {
	s := NewCardStateStore()
	now := time.Now()
	s.Open(ApprovalCard{ApprovalID: "a1", RunID: "r1", Action: "email.send", Summary: "Send reply"}, now)
	s.Open(ApprovalCard{ApprovalID: "a2", RunID: "r2", Action: "git.push", Summary: "Push branch"}, now.Add(time.Second))

	if len(s.ListOpen("r1")) != 1 {
		t.Fatal("expected 1 open card for r1")
	}
	if len(s.ListOpen("")) != 2 {
		t.Fatal("expected 2 open cards total")
	}
	if !s.Resolve("a1", "resolved", now.Add(2*time.Second)) {
		t.Fatal("resolve failed")
	}
	if len(s.ListOpen("r1")) != 0 || len(s.ListOpen("")) != 1 {
		t.Fatal("resolved card should leave open list")
	}
}
