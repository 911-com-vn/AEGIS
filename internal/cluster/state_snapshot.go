package cluster

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"
)

// F17-Δ7 #38: Atomic non-secret state snapshot (mode 0600) storing only IDs
// and timestamps (revoked sessions, route cutoffs) across gateway restarts
// (adapted from OpenBot `docs/architecture/signal-restart.md`).
// F17-Δ21 #311: Wrapped in ChecksummedSnapshot for SHA-256 integrity verification.

var ErrSnapshotChecksumMismatch = errors.New("state snapshot checksum mismatch")

type NonSecretStateSnapshot struct {
	WrittenAt         time.Time `json:"written_at"`
	RevokedSessions   []string  `json:"revoked_sessions,omitempty"`
	RevokedPrincipals []string  `json:"revoked_principals,omitempty"`
	CutoffUnix        int64     `json:"cutoff_unix,omitempty"`
}

func WriteStateSnapshot(path string, snap NonSecretStateSnapshot) error {
	if snap.WrittenAt.IsZero() {
		snap.WrittenAt = time.Now().UTC()
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	inner, err := json.Marshal(snap)
	if err != nil {
		return err
	}
	wrapped := WrapSnapshotChecksum(inner)
	data, err := json.Marshal(wrapped)
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func ReadStateSnapshot(path string) (NonSecretStateSnapshot, error) {
	var snap NonSecretStateSnapshot
	raw, err := os.ReadFile(path)
	if err != nil {
		return snap, err
	}
	var env ChecksummedSnapshot
	if err := json.Unmarshal(raw, &env); err == nil && len(env.Payload) > 0 && env.SHA256 != "" {
		if !VerifySnapshotChecksum(env) {
			return snap, ErrSnapshotChecksumMismatch
		}
		err = json.Unmarshal(env.Payload, &snap)
		return snap, err
	}
	err = json.Unmarshal(raw, &snap)
	return snap, err
}
