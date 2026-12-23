package audit

import (
	"bytes"
	"testing"
)

// The hash chain is the security property the whole ledger rests on: a
// row's prev_hash must be the previous row's row_hash. chainHashes is the
// pure function that computes it for a batch, so it can be tested without
// a database.

func TestChainHashesLinksEachRowToThePrevious(t *testing.T) {
	evs := []Event{ev("a"), ev("b"), ev("c")}
	prevs, hashes := chainHashes(GenesisHash, evs)

	if len(prevs) != len(evs) || len(hashes) != len(evs) {
		t.Fatalf("got %d prevs / %d hashes for %d events", len(prevs), len(hashes), len(evs))
	}
	if !bytes.Equal(prevs[0], GenesisHash) {
		t.Fatalf("row 0 prev_hash = %x, want the genesis hash", prevs[0])
	}
	for i := 1; i < len(evs); i++ {
		if !bytes.Equal(prevs[i], hashes[i-1]) {
			t.Fatalf("row %d prev_hash = %x, want row %d row_hash = %x", i, prevs[i], i-1, hashes[i-1])
		}
	}
	// Each row_hash must be the hash of that row over its own prev_hash.
	for i := range evs {
		if want := HashChain(prevs[i], evs[i]); !bytes.Equal(hashes[i], want) {
			t.Fatalf("row %d row_hash = %x, want %x", i, hashes[i], want)
		}
	}
}

func TestChainHashesContinuesFromAnExistingHead(t *testing.T) {
	head := HashChain(GenesisHash, ev("existing"))
	evs := []Event{ev("next")}
	prevs, hashes := chainHashes(head, evs)
	if !bytes.Equal(prevs[0], head) {
		t.Fatalf("prev_hash = %x, want the existing head %x", prevs[0], head)
	}
	if !bytes.Equal(hashes[0], HashChain(head, evs[0])) {
		t.Fatal("row_hash was not computed over the supplied head")
	}
}

func TestChainHashesEmptyBatch(t *testing.T) {
	prevs, hashes := chainHashes(GenesisHash, nil)
	if len(prevs) != 0 || len(hashes) != 0 {
		t.Fatalf("empty batch produced %d prevs / %d hashes", len(prevs), len(hashes))
	}
}

// The batch's chain must be the same chain the row-at-a-time path would
// produce, otherwise a batched write and a single write of the same events
// would hash differently.
func TestChainHashesMatchesRowAtATimeAppend(t *testing.T) {
	evs := []Event{ev("a"), ev("b"), ev("c")}
	prevs, hashes := chainHashes(GenesisHash, evs)

	// Walk the chain the way PostgresLedger.Append does: one event at a
	// time, each starting from the previous row's hash.
	prev := GenesisHash
	for i, e := range evs {
		if !bytes.Equal(prevs[i], prev) {
			t.Fatalf("row %d: batch prev %x != row-at-a-time prev %x", i, prevs[i], prev)
		}
		h := HashChain(prev, e)
		if !bytes.Equal(hashes[i], h) {
			t.Fatalf("row %d: batch hash %x != row-at-a-time hash %x", i, hashes[i], h)
		}
		prev = h
	}
}
