package cluster

import "testing"

func TestStoppable(t *testing.T) {
	for status, want := range map[string]bool{RunQueued: true, RunRunning: true, RunOrphaned: true, RunCompleted: false, RunFailed: false, RunCancelled: false} {
		if Stoppable(status) != want {
			t.Errorf("Stoppable(%s) = %v", status, !want)
		}
	}
}
