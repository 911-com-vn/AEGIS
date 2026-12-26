package audit

import (
	"crypto/sha256"
	"encoding/json"
	"os"
	"testing"
	"time"
)

func precisionEvent(at time.Time) Event {
	return Event{OccurredAt: at, TenantID: "tnt_default", WorkspaceID: "ws_a", PrincipalID: "usr_a",
		AuthorityChain: []string{"usr_a"}, Action: "probe", Outcome: "ok"}
}

// Rows written before HashChain normalised the time were hashed with
// nanoseconds, which Postgres does not keep. They must still verify.
func TestVerifyChainAcceptsRowsHashedWithNanoseconds(t *testing.T) {
	zone := time.FixedZone("ICT", 7*3600)
	for _, at := range []time.Time{
		time.Date(2026, 12, 1, 10, 0, 0, 123456789, time.UTC),
		time.Date(2026, 12, 1, 10, 0, 0, 123456999, zone),
	} {
		payload, _ := json.Marshal(precisionEvent(at))
		old := sha256.Sum256(payload) // genesis prev hash is empty
		stored := precisionEvent(at.Truncate(time.Microsecond))
		row := ChainRow{Seq: 1, Event: stored, PrevHash: GenesisHash, RowHash: old[:]}
		if at, _, _ := VerifyChain([]ChainRow{row}); at != -1 {
			t.Errorf("legacy row %v reported broken", stored.OccurredAt)
		}
		row.Event.Outcome = "deny"
		if at, _, _ := VerifyChain([]ChainRow{row}); at != 0 {
			t.Error("an altered legacy row verified")
		}
	}
}

func TestPostgresChainVerifiesNanosecondTimes(t *testing.T) {
	dsn := os.Getenv("AEGIS_TEST_PG")
	if dsn == "" {
		t.Skip("set AEGIS_TEST_PG to run")
	}
	l, err := NewPostgresLedger(t.Context(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	at := time.Now().Truncate(time.Microsecond).Add(789 * time.Nanosecond)
	first, err := l.Append(t.Context(), precisionEvent(at))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := l.AppendBatch(t.Context(), []Event{precisionEvent(at), precisionEvent(at.UTC())}); err != nil {
		t.Fatal(err)
	}
	rows, err := l.ReplayChain(t.Context(), first-1, 3)
	if err != nil || len(rows) != 3 {
		t.Fatalf("%d rows, %v", len(rows), err)
	}
	for i, r := range rows {
		if string(HashChain(r.PrevHash, r.Event)) != string(r.RowHash) {
			t.Errorf("row %d does not recompute", i)
		}
	}
}
