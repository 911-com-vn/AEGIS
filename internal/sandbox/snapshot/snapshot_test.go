package snapshot

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/klauspost/compress/zstd"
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

func makeZstdTar(t *testing.T, write func(*tar.Writer)) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw, err := zstd.NewWriter(&buf)
	if err != nil {
		t.Fatal(err)
	}
	tw := tar.NewWriter(zw)
	write(tw)
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestSnapshotRestoreBlocksDecompressionBomb(t *testing.T) {
	// 2 MiB of zeros compresses to ~100 bytes in zstd.
	zeros := make([]byte, 2<<20)
	archive := makeZstdTar(t, func(tw *tar.Writer) {
		_ = tw.WriteHeader(&tar.Header{Name: "bomb.bin", Mode: 0o600, Size: int64(len(zeros)), Typeflag: tar.TypeReg})
		_, _ = tw.Write(zeros)
	})
	if len(archive) > 4096 {
		t.Fatalf("expected highly compressed test archive, got %d bytes", len(archive))
	}
	dst := t.TempDir()
	var mgr Manager
	err := mgr.Restore(context.Background(), dst, bytes.NewReader(archive), 4096)
	if !errors.Is(err, ErrSnapshotLimit) {
		t.Fatalf("expected ErrSnapshotLimit on decompression bomb, got %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(dst, "bomb.bin")); !os.IsNotExist(statErr) {
		t.Fatal("decompression bomb file must not remain on disk")
	}
}

func TestSnapshotRestoreBlocksSymlinkEntries(t *testing.T) {
	archive := makeZstdTar(t, func(tw *tar.Writer) {
		_ = tw.WriteHeader(&tar.Header{Name: "escape", Typeflag: tar.TypeSymlink, Linkname: "/etc/passwd"})
	})
	var mgr Manager
	if err := mgr.Restore(context.Background(), t.TempDir(), bytes.NewReader(archive), 1<<20); err == nil {
		t.Fatal("expected symlink entry rejected")
	}
}
