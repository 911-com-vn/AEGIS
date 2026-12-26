package cluster

import "testing"

func TestParentIsKeptAndLineageEndsAtTheRoot(t *testing.T) {
	check := func(t *testing.T, s RunStore) {
		add := func(id, parent string) {
			s.SetRecord(RunRecord{RunID: id, TaskID: "tsk_parent", WorkspaceID: "ws_a", Status: RunQueued, ParentRunID: parent})
		}
		add("run_parent_0", "")
		add("run_parent_1", "run_parent_0")
		add("run_parent_2", "run_parent_1")
		add("run_parent_lost", "run_parent_missing")
		s.SetRecord(RunRecord{RunID: "run_parent_2", Status: RunRunning, ParentRunID: "run_parent_0"})
		line, ok := Lineage(s, "run_parent_2")
		if !ok || len(line) != 3 || line[1].RunID != "run_parent_1" || line[2].RunID != "run_parent_0" {
			t.Errorf("lineage %+v, %v", line, ok)
		}
		if line, ok := Lineage(s, "run_parent_lost"); ok {
			t.Errorf("missing parent: %+v", line)
		}
		if _, ok := Lineage(s, ""); ok {
			t.Error("no run has a lineage")
		}
		if recs, err := s.ListByTask("tsk_parent"); err != nil || len(recs) != 4 {
			t.Errorf("list %+v, %v", recs, err)
		}
	}
	t.Run("memory", func(t *testing.T) { check(t, NewRunStateStore()) })
	t.Run("postgres", func(t *testing.T) {
		s, dsn := newTestPgStore(t)
		cleanupRuns(t, dsn, "tsk_parent")
		defer cleanupRuns(t, dsn, "tsk_parent")
		check(t, s)
	})
}

func TestLineageEndsOnALoop(t *testing.T) {
	s := NewRunStateStore()
	s.SetRecord(RunRecord{RunID: "run_a", ParentRunID: "run_b"})
	s.SetRecord(RunRecord{RunID: "run_b", ParentRunID: "run_a"})
	if _, ok := Lineage(s, "run_a"); ok {
		t.Fatal("a loop has no root")
	}
}
