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
const (
	AlwaysExcludedDir      = ".aegis-state"
	defaultMaxRestoreBytes = 256 << 20 // 256 MiB decompressed cap when caller passes maxBytes <= 0
	maxSnapshotEntries     = 10000
)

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

// Restore extracts a tar+zstd stream into destDir while blocking path traversal,
// symlinks/hardlinks, decompression bombs (capping BOTH compressed input and
// decompressed extracted bytes), and skipping writes into AlwaysExcludedDir.
func (m *Manager) Restore(ctx context.Context, destDir string, r io.Reader, maxBytes int64) error {
	if !m.tryLock() {
		return ErrSnapshotBusy
	}
	defer m.unlock()

	var compCounter *limitCheckReader
	var src io.Reader = r
	if maxBytes > 0 {
		compCounter = &limitCheckReader{r: r, max: maxBytes}
		src = compCounter
	}
	decompBudget := maxBytes
	if decompBudget <= 0 {
		decompBudget = defaultMaxRestoreBytes
	}
	zr, err := zstd.NewReader(src)
	if err != nil {
		return err
	}
	defer zr.Close()
	tr := tar.NewReader(zr)
	cleanDest := filepath.Clean(destDir)
	var totalExtracted int64
	entries := 0
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			if compCounter != nil && compCounter.exceeded {
				return ErrSnapshotLimit
			}
			return nil
		}
		if err != nil {
			if compCounter != nil && compCounter.exceeded {
				return ErrSnapshotLimit
			}
			return err
		}
		entries++
		if entries > maxSnapshotEntries {
			return ErrSnapshotLimit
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
		case tar.TypeSymlink, tar.TypeLink:
			return errors.New("snapshot: symlink or hardlink entry rejected")
		case tar.TypeDir:
			if err := ensureNoSymlinkPrefix(cleanDest, target); err != nil {
				return err
			}
			if err := os.MkdirAll(target, 0o700); err != nil {
				return err
			}
		case tar.TypeReg:
			if err := ensureNoSymlinkPrefix(cleanDest, target); err != nil {
				return err
			}
			if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
				return err
			}
			if hdr.Size < 0 || hdr.Size > decompBudget-totalExtracted {
				return ErrSnapshotLimit
			}
			f, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, os.FileMode(hdr.Mode)&0o700)
			if err != nil {
				return err
			}
			remaining := decompBudget - totalExtracted
			written, copyErr := io.Copy(f, io.LimitReader(tr, remaining+1))
			closeErr := f.Close()
			totalExtracted += written
			if totalExtracted > decompBudget {
				_ = os.Remove(target)
				return ErrSnapshotLimit
			}
			if copyErr != nil {
				_ = os.Remove(target)
				return copyErr
			}
			if closeErr != nil {
				return closeErr
			}
		}
	}
}

// ensureNoSymlinkPrefix rejects extraction if target or any existing intermediate
// path component under cleanDest is a symlink (prevents symlink-following writes).
func ensureNoSymlinkPrefix(cleanDest, target string) error {
	rel, err := filepath.Rel(cleanDest, target)
	if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
		return errors.New("snapshot: path traversal rejected")
	}
	cur := cleanDest
	for _, seg := range strings.Split(filepath.ToSlash(rel), "/") {
		if seg == "" || seg == "." {
			continue
		}
		cur = filepath.Join(cur, seg)
		info, err := os.Lstat(cur)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return errors.New("snapshot: symlink target rejected")
		}
	}
	return nil
}

type limitCheckReader struct {
	r        io.Reader
	n        int64
	max      int64
	exceeded bool
}

func (l *limitCheckReader) Read(p []byte) (int, error) {
	if l.max > 0 && l.n >= l.max {
		var probe [1]byte
		n, err := l.r.Read(probe[:])
		if n > 0 {
			l.exceeded = true
			return 0, ErrSnapshotLimit
		}
		if err != nil {
			return 0, err
		}
		return 0, io.EOF
	}
	if l.max > 0 && int64(len(p)) > l.max-l.n {
		p = p[:l.max-l.n]
	}
	n, err := l.r.Read(p)
	l.n += int64(n)
	return n, err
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
