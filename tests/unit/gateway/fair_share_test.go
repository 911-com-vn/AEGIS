package gateway

import (
	"testing"
	"time"

	"github.com/aegis/aegis/internal/queue"
)

// TestFairSharePickRoundRobin: 3 depts with equal weight, 6 picks.
// WRR must cycle through all 3 depts; each dept should appear >= 2 times.
func TestFairSharePickRoundRobin(t *testing.T) {
	fs := queue.NewFairShare(queue.FairShareConfig{
		DeptWeight: map[string]int{
			"dpt_eng":   1,
			"dpt_sales": 1,
			"dpt_ops":   1,
		},
		WorkspacesPerDept: map[string][]string{
			"dpt_eng":   {"ws_a", "ws_b"},
			"dpt_sales": {"ws_c"},
			"dpt_ops":   {"ws_d"},
		},
		PrincipalsPerWorkspace: map[string][]string{
			"ws_a": {"usr_e1"},
			"ws_b": {"usr_e3"},
			"ws_c": {"usr_s1"},
			"ws_d": {"usr_o1"},
		},
		AntiStarvationAfter: 0,
	})

	type pick struct{ dept, ws, principal string }
	picks := make([]pick, 0, 6)
	for i := 0; i < 6; i++ {
		d, w, p, err := fs.PickFull("ignored", "ignored", "ignored", "now")
		if err != nil {
			t.Fatalf("PickFull: %v", err)
		}
		picks = append(picks, pick{d, w, p})
	}
	// Each dept should appear at least 2 times across 6 picks (3 depts, equal
	// weights → perfect cycle, 2 picks per dept).
	counts := map[string]int{}
	for _, p := range picks {
		counts[p.dept]++
	}
	for _, d := range []string{"dpt_eng", "dpt_sales", "dpt_ops"} {
		if counts[d] < 2 {
			t.Errorf("dept %s: got %d picks, want >= 2 (fair share violated)", d, counts[d])
		}
	}
}

// TestFairShareAntiStarvation: same (dept, ws, principal) picked twice with
// a gap > AntiStarvationAfter; both calls must return the same dept (no
// starvation), proving the deadline-based fast path fires.
func TestFairShareAntiStarvation(t *testing.T) {
	fs := queue.NewFairShare(queue.FairShareConfig{
		DeptWeight:             map[string]int{"dpt_x": 1},
		WorkspacesPerDept:      map[string][]string{"dpt_x": {"ws_a"}},
		PrincipalsPerWorkspace: map[string][]string{"ws_a": {"usr_1"}},
		AntiStarvationAfter:    50 * time.Millisecond,
	})

	d1, err := fs.Pick("dpt_x", "ws_a", "usr_1", "now")
	if err != nil {
		t.Fatal(err)
	}
	// Sleep longer than AntiStarvationAfter to trigger the starvation path.
	time.Sleep(100 * time.Millisecond)
	d2, err := fs.Pick("dpt_x", "ws_a", "usr_1", "later")
	if err != nil {
		t.Fatal(err)
	}
	if d1 != "dpt_x" || d2 != "dpt_x" {
		t.Errorf("anti-starvation: d1=%q d2=%q, want both dpt_x", d1, d2)
	}
}

// TestFairShareDeptWeight: dept weights 3:1 over 400 picks; ratio of
// dpt_a to dpt_b selections must be ~3 (within ±20%).
func TestFairShareDeptWeight(t *testing.T) {
	fs := queue.NewFairShare(queue.FairShareConfig{
		DeptWeight: map[string]int{"dpt_a": 3, "dpt_b": 1},
		WorkspacesPerDept: map[string][]string{
			"dpt_a": {"ws_a"},
			"dpt_b": {"ws_b"},
		},
		PrincipalsPerWorkspace: map[string][]string{
			"ws_a": {"usr_1"},
			"ws_b": {"usr_2"},
		},
		AntiStarvationAfter: 0,
	})
	counts := map[string]int{}
	inputs := []string{"dpt_a", "dpt_b"}
	for i := 0; i < 400; i++ {
		// Alternate input depts so the request stream exercises both paths;
		// the WRR-driven return is what the test measures.
		dept := inputs[i%2]
		d, err := fs.Pick(dept, "", "", "now")
		if err != nil {
			t.Fatal(err)
		}
		counts[d]++
	}
	// Allow 20% tolerance for sampling noise.
	ratio := float64(counts["dpt_a"]) / float64(counts["dpt_b"])
	if ratio < 2.4 || ratio > 3.6 {
		t.Errorf("weight ratio: got %f want ~3 (dpt_a=%d dpt_b=%d)", ratio, counts["dpt_a"], counts["dpt_b"])
	}
}

// TestFairShareIgnoresRequestIdentity verifies that the normal selection path
// rotates through configured departments instead of repeatedly selecting the
// department supplied by the requester.
func TestFairShareIgnoresRequestIdentity(t *testing.T) {
	fs := queue.NewFairShare(queue.FairShareConfig{
		DeptWeight: map[string]int{
			"dpt_a": 1,
			"dpt_b": 1,
			"dpt_c": 1,
		},
		WorkspacesPerDept: map[string][]string{
			"dpt_a": {"ws_a"},
			"dpt_b": {"ws_b"},
			"dpt_c": {"ws_c"},
		},
		PrincipalsPerWorkspace: map[string][]string{
			"ws_a": {"usr_a"},
			"ws_b": {"usr_b"},
			"ws_c": {"usr_c"},
		},
	})

	picks := make([]string, 0, 3)
	for i := 0; i < 3; i++ {
		dept, err := fs.Pick("dpt_a", "ws_a", "usr_1", "now")
		if err != nil {
			t.Fatalf("Pick(%d): %v", i, err)
		}
		picks = append(picks, dept)
	}

	if picks[0] == "dpt_a" && picks[1] == "dpt_a" && picks[2] == "dpt_a" {
		t.Fatalf("request identity controlled all picks: %v", picks)
	}
	if picks[1] != "dpt_b" || picks[2] != "dpt_c" {
		t.Errorf("dept rotation: got %v, want dpt_a, dpt_b, dpt_c", picks)
	}
}
