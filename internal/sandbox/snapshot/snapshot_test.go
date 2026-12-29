package snapshot

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestSnapshotSaveRestoreAndAlwaysExclude(t *testing.T) {
	src := t.TempDir()
	dst := t.TempDir()
	_ = os.MkdirAll(filepath.Join(src, AlwaysExcludedDir), 0o700)
	_ = os.WriteFile(filepath.Join(src, AlwaysExcludedDir, "secret.db"), []byte("internal"), 0o600)
	_ = os.WriteFile(filepath.Join(src, "keep.txt"), []byte("hello-aegis"), 0o600)
	_ = os.WriteFile(filepath.Join(src, "skip.log"), []byte("noise"), 0o600)

	var mgr Manager
	var buf bytes.Buffer
	if _, err := mgr.Save(context.Background(), src, []string{"*.log"}, 1<<20, &buf); err != nil {
		t.Fatalf("save failed: %v", err)
	}
	if err := mgr.Restore(context.Background(), dst, &buf, 1<<20); err != nil {
		t.Fatalf("restore failed: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(dst, "keep.txt"))
	if err != nil || string(got) != "hello-aegis" {
		t.Fatalf("expected keep.txt restored, got %q %v", got, err)
	}
	if _, err := os.Stat(filepath.Join(dst, "skip.log")); !os.IsNotExist(err) {
		t.Fatal("expected skip.log excluded")
	}
	if _, err := os.Stat(filepath.Join(dst, AlwaysExcludedDir, "secret.db")); !os.IsNotExist(err) {
		t.Fatal("expected internal state dir always excluded")
	}
}
