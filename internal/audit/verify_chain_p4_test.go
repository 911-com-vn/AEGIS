package audit

import (
	"testing"
)

func TestVerifyChainMidSliceFromSeqGreaterThanOne(t *testing.T) {
	r1 := mkRow(GenesisHash, "a")
	r1.Seq = 1
	r2 := mkRow(r1.RowHash, "ab")
	r2.Seq = 2
	r3 := mkRow(r2.RowHash, "abc")
	r3.Seq = 3

	// Verifying a mid-chain slice starting at Seq 2 (--from-seq 1) must pass.
	if idx, _, _ := VerifyChain([]ChainRow{r2, r3}); idx != -1 {
		t.Fatalf("mid-chain intact slice reported broken at %d", idx)
	}

	// Tampering r3.PrevHash must still be detected at index 1.
	r3Bad := r3
	r3Bad.PrevHash = []byte{0xde, 0xad}
	if idx, _, _ := VerifyChain([]ChainRow{r2, r3Bad}); idx != 1 {
		t.Fatalf("tampered mid-chain slice reported broken at %d, want 1", idx)
	}
}
