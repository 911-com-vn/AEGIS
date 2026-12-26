package audit

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"
)

// A new column must not change the hash of rows written before it existed.
func TestRunStartedByLeavesOldHashesAlone(t *testing.T) {
	b, _ := json.Marshal(Event{Action: "approval.approve"})
	if strings.Contains(string(b), "run_started_by") {
		t.Fatalf("empty run_started_by is part of the hashed JSON: %s", b)
	}
}

func TestPostgresRunStartedBy(t *testing.T) {
	dsn := os.Getenv("AEGIS_TEST_PG")
	if dsn == "" {
		t.Skip("set AEGIS_TEST_PG to run")
	}
	l, err := NewPostgresLedger(t.Context(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	ev := func(by string) Event {
		return Event{OccurredAt: time.Now().UTC().Truncate(time.Microsecond), TenantID: "tnt_default", WorkspaceID: "ws_a", PrincipalID: "usr_a",
			AuthorityChain: []string{"usr_a"}, Action: "approval.approve", Outcome: "ok", RunStartedBy: by}
	}
	first, err := l.Append(t.Context(), ev("usr_a"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := l.AppendBatch(t.Context(), []Event{ev("usr_b"), ev("")}); err != nil {
		t.Fatal(err)
	}
	rows, err := l.ReplayChain(t.Context(), first-1, 3)
	if err != nil || len(rows) != 3 {
		t.Fatalf("%d rows, %v", len(rows), err)
	}
	evs, err := l.Replay(t.Context(), first-1, 3)
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range []string{"usr_a", "usr_b", ""} {
		if rows[i].Event.RunStartedBy != want || evs[i].RunStartedBy != want {
			t.Errorf("row %d: %q / %q want %q", i, rows[i].Event.RunStartedBy, evs[i].RunStartedBy, want)
		}
		e := rows[i].Event
		e.OccurredAt = e.OccurredAt.UTC()
		if string(HashChain(rows[i].PrevHash, e)) != string(rows[i].RowHash) {
			t.Errorf("row %d does not verify", i)
		}
	}
}
