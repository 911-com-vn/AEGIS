package queue

import "testing"

func TestParseDeptRosterAlwaysDefault(t *testing.T) {
	got := ParseDeptRoster("dpt_eng,dpt_ops")
	if len(got) != 3 || got[0] != "dpt_eng" || got[1] != "dpt_ops" || got[2] != "dpt_default" {
		t.Fatalf("%v", got)
	}
	if got := ParseDeptRoster(""); len(got) != 1 || got[0] != "dpt_default" {
		t.Fatalf("empty csv: %v", got)
	}
}

func TestParseDeptWeights(t *testing.T) {
	m := ParseDeptWeights("dpt_eng=3,dpt_ops=1,nope,dpt_x=0")
	if m["dpt_eng"] != 3 || m["dpt_ops"] != 1 {
		t.Fatalf("%v", m)
	}
	if _, ok := m["dpt_x"]; ok {
		t.Fatal("zero weight must be omitted so max(w,1) applies at build")
	}
}

func TestBuildAsynqQueues(t *testing.T) {
	q := BuildAsynqQueues([]string{"dpt_eng", "dpt_default"}, map[string]int{"dpt_eng": 3})
	if q["fast:dpt_eng"] != 15 {
		t.Fatalf("fast:dpt_eng=%d", q["fast:dpt_eng"])
	}
	if q["slow:dpt_default"] != 1 {
		t.Fatalf("slow:dpt_default=%d", q["slow:dpt_default"])
	}
	if _, ok := q["fast"]; ok {
		t.Fatal("bare lane names must not remain")
	}
}
