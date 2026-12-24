package cluster

import (
	"path/filepath"
	"testing"
)

func TestNonSecretStateSnapshotRoundTrip(t *testing.T) {
	p := filepath.Join(t.TempDir(), "state-snapshot.json")
	in := NonSecretStateSnapshot{RevokedSessions: []string{"s1"}, CutoffUnix: 12345}
	if err := WriteStateSnapshot(p, in); err != nil {
		t.Fatalf("write: %v", err)
	}
	got, err := ReadStateSnapshot(p)
	if err != nil || len(got.RevokedSessions) != 1 || got.CutoffUnix != 12345 {
		t.Fatalf("read mismatch: %+v err=%v", got, err)
	}
}
