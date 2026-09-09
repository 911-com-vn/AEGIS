// internal/audit/verify_chain_test.go — P1-C5 regression guard.
//
// VerifyChain is a pure function: it walks a slice of ChainRow and
// detects (a) prev_hash mismatches and (b) HashChain drift. These
// tests exercise both failure modes; the aegis audit verify CLI
// (cmd/aegis-cli/audit_verify.go) is a thin shell over this.
package audit

import (
	"testing"
	"time"

	"github.com/aegis/aegis/internal/auth"
)

// mkRow builds a ChainRow whose prev_hash is the previous row's row_hash
// (so the chain is intact) and whose row_hash = HashChain(prev, ev).
func mkRow(prev []byte, idSuffix string) ChainRow {
	ev := Event{
		OccurredAt:  time.Unix(1700000000, 0).UTC(),
		TenantID:    "tnt_tnt_unknown",
		WorkspaceID: "ws_x",
		Principal:   auth.Principal{ID: "usr_alice", Kind: auth.KindHuman},
		PrincipalID: "usr_alice",
		Action:      "GET /api/v1/" + idSuffix,
		Outcome:     "ok",
	}
	rowHash := HashChain(prev, ev)
	return ChainRow{Seq: int64(len(idSuffix)), Event: ev, PrevHash: append([]byte{}, prev...), RowHash: rowHash}
}

func TestVerifyChainIntact(t *testing.T) {
	r1 := mkRow(GenesisHash, "x")
	r2 := mkRow(r1.RowHash, "xy")
	r3 := mkRow(r2.RowHash, "xyz")
	rows := []ChainRow{r1, r2, r3}

	idx, _, _ := VerifyChain(rows)
	if idx != -1 {
		t.Errorf("intact chain reported broken at row %d", idx)
	}
}

func TestVerifyChainDetectsPrevHashMismatch(t *testing.T) {
	r1 := mkRow(GenesisHash, "x")
	r2 := mkRow(r1.RowHash, "xy")
	// Tamper: r2's prev_hash no longer points to r1's row_hash.
	r2.PrevHash = []byte{0x00, 0x01, 0x02}
	rows := []ChainRow{r1, r2}

	idx, expected, got := VerifyChain(rows)
	if idx != 1 {
		t.Errorf("expected break at row 1, got %d", idx)
	}
	if string(expected) != string(r1.RowHash) {
		t.Errorf("expected = r1.row_hash; got %x", expected)
	}
	if string(got) != string(r2.PrevHash) {
		t.Errorf("got = r2.PrevHash (tampered); got %x", got)
	}
}

func TestVerifyChainDetectsRowHashDrift(t *testing.T) {
	r1 := mkRow(GenesisHash, "x")
	r2 := mkRow(r1.RowHash, "xy")
	// Tamper: r2's row_hash doesn't match HashChain(prev, r2.event).
	r2.RowHash = []byte{0x99, 0x98, 0x97}
	rows := []ChainRow{r1, r2}

	idx, expected, got := VerifyChain(rows)
	if idx != 1 {
		t.Errorf("expected break at row 1, got %d", idx)
	}
	// expected = HashChain(r1.row_hash, r2.event); got = r2.RowHash (tampered)
	if len(expected) != 32 {
		t.Errorf("expected hash should be 32 bytes, got %d", len(expected))
	}
	if string(got) != "\x99\x98\x97" {
		t.Errorf("got = tampered r2.RowHash; got %x", got)
	}
}

func TestVerifyChainEmpty(t *testing.T) {
	idx, _, _ := VerifyChain(nil)
	if idx != -1 {
		t.Errorf("empty chain reported broken at %d", idx)
	}
}
