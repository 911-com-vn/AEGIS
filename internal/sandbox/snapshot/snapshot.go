package snapshot

import (
	"archive/tar"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync/atomic"

	"github.com/klauspost/compress/zstd"
)

// DF-05: Streaming tar+zstd home snapshot with single-operation gate,
// hard-excluded internal runtime state dir, and caller-enforced byte limit
// (uses klauspost/compress/zstd already in go.mod).

var (
	ErrSnapshotBusy  = errors.New("snapshot_busy")
	ErrSnapshotLimit = errors.New("snapshot_size_limit_exceeded")
)

// AlwaysExcludedDir is unconditionally excluded and cannot be re-included by user rules.
const AlwaysExcludedDir = ".aegis-state"

type Manager struct {
	busy atomic.Bool
}

func (m *Manager) tryLock() bool { return m.busy.CompareAndSwap(false, true) }
func (m *Manager) unlock()       { m.busy.Store(false) }

// Save streams rootDir as tar+zstd into w, respecting excludes and maxBytes (0 = unbounded).
// Always excludes AlwaysExcludedDir regardless of excludes.
func (m *Manager) Save(ctx context.Context, rootDir string, excludes []string, maxBytes int64, w io.Writer) (int64, error) {
	if !m.tryLock() {
		return 0, ErrSnapshotBusy
	}
	defer m.unlock()

	cw := &countingWriter{w: w, max: maxBytes}
	zw, err := zstd.NewWriter(cw)
	if err != nil {
		return 0, err
	}
	tw := tar.NewWriter(zw)

	walkErr := filepath.WalkDir(rootDir, func(fullPath string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		rel, err := filepath.Rel(rootDir, fullPath)
		if err != nil || rel == "." {
			return nil
		}
		slashRel := filepath.ToSlash(rel)
		if isAlwaysExcluded(slashRel) || matchesAnyExclude(slashRel, excludes) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		hdr, err := tar.FileInfoHeader(info, "")
		if err != nil {
			return err
		}
		hdr.Name = slashRel
		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		f, err := os.Open(fullPath)
		if err != nil {
			return err
		}
		defer func() { _ = f.Close() }()
		_, err = io.Copy(tw, f)
		return err
	})
	closeTarErr := tw.Close()
	closeZstdErr := zw.Close()
	if walkErr != nil {
		return cw.n, walkErr
	}
	if closeTarErr != nil {
		return cw.n, closeTarErr
	}
	if closeZstdErr != nil {
		return cw.n, closeZstdErr
	}
	return cw.n, nil
}

// Restore extracts a tar+zstd stream into destDir while blocking path traversal
// and skipping writes into AlwaysExcludedDir.
func (m *Manager) Restore(ctx context.Context, destDir string, r io.Reader, maxBytes int64) error {
	if !m.tryLock() {
		return ErrSnapshotBusy
	}
	defer m.unlock()

	var src io.Reader = r
	if maxBytes > 0 {
		src = io.LimitReader(r, maxBytes+1)
	}
	zr, err := zstd.NewReader(src)
	if err != nil {
		return err
	}
	defer zr.Close()
	tr := tar.NewReader(zr)
	cleanDest := filepath.Clean(destDir)
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		cleanName := path.Clean("/" + strings.TrimPrefix(filepath.ToSlash(hdr.Name), "/"))
		cleanName = strings.TrimPrefix(cleanName, "/")
		if cleanName == "" || isAlwaysExcluded(cleanName) {
			continue
		}
		target := filepath.Join(cleanDest, filepath.FromSlash(cleanName))
		if !strings.HasPrefix(target, cleanDest+string(filepath.Separator)) && target != cleanDest {
			return errors.New("snapshot: path traversal rejected")
		}
		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0o700); err != nil {
				return err
			}
		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
				return err
			}
			f, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, os.FileMode(hdr.Mode)&0o700)
			if err != nil {
				return err
			}
			_, copyErr := io.Copy(f, tr)
			closeErr := f.Close()
			if copyErr != nil {
				return copyErr
			}
			if closeErr != nil {
				return closeErr
			}
		}
	}
}

func isAlwaysExcluded(slashRel string) bool {
	return slashRel == AlwaysExcludedDir || strings.HasPrefix(slashRel, AlwaysExcludedDir+"/")
}

func matchesAnyExclude(slashRel string, patterns []string) bool {
	base := path.Base(slashRel)
	for _, p := range patterns {
		p = strings.TrimSpace(strings.TrimSuffix(p, "/"))
		if p == "" {
			continue
		}
		if ok, _ := path.Match(p, base); ok {
			return true
		}
		if ok, _ := path.Match(p, slashRel); ok {
			return true
		}
		if slashRel == p || strings.HasPrefix(slashRel, p+"/") {
			return true
		}
	}
	return false
}

type countingWriter struct {
	w   io.Writer
	n   int64
	max int64
}

func (c *countingWriter) Write(p []byte) (int, error) {
	if c.max > 0 && c.n+int64(len(p)) > c.max {
		return 0, ErrSnapshotLimit
	}
	n, err := c.w.Write(p)
	c.n += int64(n)
	return n, err
}
