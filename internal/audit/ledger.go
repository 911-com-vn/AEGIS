// Package audit provides the append-only audit ledger with hash chain.
package audit

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"

	"github.com/aegis/aegis/internal/auth"
)

// Event is a single audit row.
type Event struct {
	OccurredAt     time.Time      `json:"occurred_at"`
	TenantID       string         `json:"tenant_id"`
	DeptID         string         `json:"dept_id,omitempty"`
	WorkspaceID    string         `json:"workspace_id"`
	TaskID         string         `json:"task_id,omitempty"`
	RunID          string         `json:"run_id,omitempty"`
	Principal      auth.Principal `json:"-"`
	PrincipalID    string         `json:"principal_id"`
	AuthorityChain []string       `json:"authority_chain"`
	Action         string         `json:"action"`
	FeatureFlag    string         `json:"feature_flag,omitempty"`
	Command        string         `json:"command,omitempty"`
	Outcome        string         `json:"outcome"`
	ApprovalID     string         `json:"approval_id,omitempty"`
	// RunStartedBy is set on approval decisions: who started the run the
	// approval belongs to. Equal to PrincipalID when they decided on their own
	// run. omitempty keeps the hashes of older rows valid.
	RunStartedBy string `json:"run_started_by,omitempty"`
}

// Ledger is the interface for the audit log.
//
// P1-C5: ReplayChain and VerifyChain give callers the prev/row hashes
// so the chain can be validated end-to-end. VerifyChain is pure
// (no I/O); ReplayChain is the read counterpart of Append.
type Ledger interface {
	Append(ctx context.Context, ev Event) (int64, error) // returns ledger_seq
	Replay(ctx context.Context, afterSeq int64, limit int) ([]Event, error)
	ReplayChain(ctx context.Context, afterSeq int64, limit int) ([]ChainRow, error)
	Close() error
}

// HashChain computes the SHA-256 hash of a single Event (used as row_hash
// = SHA-256(prev_hash || canonical_json(event))).
//
// The time is hashed in UTC at microsecond precision, which is what a
// timestamptz column gives back.
func HashChain(prevHash []byte, ev Event) []byte {
	ev.OccurredAt = ev.OccurredAt.UTC().Truncate(time.Microsecond)
	return hashEvent(prevHash, ev)
}

// matchesLegacyHash reports whether rowHash was made the old way, from a time
// with nanoseconds that the database has since dropped. It tries each value the
// stored microsecond can have come from (cut off or rounded), in the zone the
// row was read in and in UTC. Every other field is still covered by the hash.
func matchesLegacyHash(prevHash []byte, ev Event, rowHash []byte) bool {
	stored := ev.OccurredAt
	zones := []time.Time{stored}
	if stored.Location() != time.UTC {
		zones = append(zones, stored.UTC())
	}
	for _, at := range zones {
		for ns := -500; ns < 1000; ns++ {
			ev.OccurredAt = at.Add(time.Duration(ns))
			if bytes.Equal(hashEvent(prevHash, ev), rowHash) {
				return true
			}
		}
	}
	return false
}

func hashEvent(prevHash []byte, ev Event) []byte {
	payload, _ := json.Marshal(ev)
	h := sha256.New()
	h.Write(prevHash)
	h.Write(payload)
	return h.Sum(nil)
}

// GenesisHash is the hash of the empty row (genesis).
var GenesisHash = []byte{}

// EncodeHash returns the hex string of a hash.
func EncodeHash(b []byte) string {
	return hex.EncodeToString(b)
}

// ErrAppendOnly is returned when UPDATE/DELETE is attempted.
var ErrAppendOnly = errors.New("audit ledger is append-only")
