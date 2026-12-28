package workitem

import (
	"errors"
	"testing"
)

func TestDependencyGraph_CyclePreventionAndWakeRecovery(t *testing.T) {
	g := NewDependencyGraph()
	if err := g.Add("wi_b", "wi_a"); err != nil {
		t.Fatal(err)
	}
	if err := g.Add("wi_c", "wi_b"); err != nil {
		t.Fatal(err)
	}
	if err := g.Add("wi_a", "wi_c"); !errors.Is(err, ErrDependencyCycle) {
		t.Fatalf("expected ErrDependencyCycle, got %v", err)
	}
	if err := g.Add("wi_c", "wi_d"); err != nil {
		t.Fatal(err)
	}

	states := map[string]string{"wi_a": StateDone, "wi_b": StateDone, "wi_d": StateRunning}
	if wake := g.FindWakeableDependents("wi_b", func(id string) string { return states[id] }); len(wake) != 0 {
		t.Fatalf("wi_c still blocked on wi_d, expected 0 wakeable, got %v", wake)
	}
	states["wi_d"] = StateDone
	wake := g.FindWakeableDependents("wi_d", func(id string) string { return states[id] })
	if len(wake) != 1 || wake[0] != "wi_c" {
		t.Fatalf("expected wi_c wakeable once wi_d done, got %v", wake)
	}
}
