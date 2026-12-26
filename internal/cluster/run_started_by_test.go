package cluster

import "testing"

func TestStartedByIsKept(t *testing.T) {
	check := func(t *testing.T, s RunStore) {
		s.SetRecord(RunRecord{RunID: "run_started_by", TaskID: "tsk_started_by", WorkspaceID: "ws_a", Status: RunQueued, StartedBy: "usr_a"})
		s.Set("run_started_by", RunRunning)
		s.SetRecord(RunRecord{RunID: "run_started_by", Status: RunCompleted, StartedBy: "usr_b"})
		if rec, _ := s.Record("run_started_by"); rec.StartedBy != "usr_a" || rec.Status != RunCompleted {
			t.Errorf("record %+v", rec)
		}
		if recs, err := s.ListByTask("tsk_started_by"); err != nil || len(recs) != 1 || recs[0].StartedBy != "usr_a" {
			t.Errorf("list %+v, %v", recs, err)
		}
	}
	t.Run("memory", func(t *testing.T) { check(t, NewRunStateStore()) })
	t.Run("postgres", func(t *testing.T) {
		s, dsn := newTestPgStore(t)
		cleanupRuns(t, dsn, "tsk_started_by")
		defer cleanupRuns(t, dsn, "tsk_started_by")
		check(t, s)
	})
}
