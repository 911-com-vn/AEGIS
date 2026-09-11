package queue

import "testing"

func TestLaneDeptQueue(t *testing.T) {
	if got := LaneDeptQueue("fast", "dpt_eng"); got != "fast:dpt_eng" {
		t.Fatalf("%q", got)
	}
	if got := LaneDeptQueue("nope", "dpt_eng"); got != "fast:dpt_eng" {
		t.Fatalf("unknown lane: %q", got)
	}
	if got := LaneDeptQueue("slow", ""); got != "slow:dpt_default" {
		t.Fatalf("empty dept: %q", got)
	}
	if got := LaneDeptQueue("slow", "evil"); got != "slow:dpt_default" {
		t.Fatalf("bad dept: %q", got)
	}
}
