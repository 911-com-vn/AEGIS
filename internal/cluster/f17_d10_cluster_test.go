package cluster

import "testing"

func TestPageRunsAndVMWake(t *testing.T) {
	p := PageRunRecords([]RunRecord{{RunID: "1"}, {RunID: "2"}, {RunID: "3"}}, 1, 1)
	if p.Total != 3 || len(p.Items) != 1 || p.Items[0].RunID != "2" {
		t.Fatalf("unexpected page: %+v", p)
	}
	r := NewVMWakeRegistry()
	r.Set(VMWakePairing{VMID: "vm1", SessionID: "s1", Asleep: true})
	if got, ok := r.Get("vm1"); !ok || !got.Asleep {
		t.Fatalf("unexpected vm pairing: %+v %v", got, ok)
	}
}
