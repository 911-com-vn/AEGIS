package audit

import "testing"

func TestAuthEventJournalBounds(t *testing.T) {
	j := NewAuthEventJournal(2)
	j.Record(AuthEvent{EventType: "login", PrincipalID: "u1", Outcome: "ok"})
	j.Record(AuthEvent{EventType: "login", PrincipalID: "u2", Outcome: "ok"})
	j.Record(AuthEvent{EventType: "revoke", PrincipalID: "u3", Outcome: "ok"})
	snap := j.Snapshot()
	if len(snap) != 2 || snap[0].PrincipalID != "u2" || snap[1].PrincipalID != "u3" {
		t.Fatalf("unexpected journal snapshot: %+v", snap)
	}
}
