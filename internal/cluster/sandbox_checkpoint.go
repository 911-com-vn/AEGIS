package cluster

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
)

const (
	// CheckpointGzipLevel = 4 matches Agno's measured sweet spot (~44% CPU time
	// of level 6 while retaining ~95% compression ratio).
	CheckpointGzipLevel = 4

	DefaultCheckpointMaxBytes   = 1 << 30 // 1 GiB
	DefaultCheckpointMaxEntries = 100_000
	maxSymlinkHops              = 40
)

var (
	ErrCheckpointUnsafePath    = errors.New("checkpoint_unsafe_path")
	ErrCheckpointSymlinkEscape = errors.New("checkpoint_symlink_escape")
	ErrCheckpointSymlinkCycle  = errors.New("checkpoint_symlink_cycle")
	ErrCheckpointLimitExceeded = errors.New("checkpoint_limit_exceeded")
	ErrCheckpointCorruptDigest = errors.New("checkpoint_digest_mismatch")
	ErrCheckpointNotFound      = errors.New("checkpoint_not_found")
)

// CheckpointLimits bounds archive byte size and entry count (AG-13).
type CheckpointLimits struct {
	MaxBytes   int64
	MaxEntries int
}

func (l CheckpointLimits) normalized() CheckpointLimits {
	if l.MaxBytes <= 0 {
		l.MaxBytes = DefaultCheckpointMaxBytes
	}
	if l.MaxEntries <= 0 {
		l.MaxEntries = DefaultCheckpointMaxEntries
	}
	return l
}

// CheckpointRef is an immutable content-addressed sandbox snapshot reference.
type CheckpointRef struct {
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
}

// IsCredentialArtifactPath returns true for files that MUST NEVER enter any
// sandbox checkpoint archive (AG-14 credential-free checkpoint invariant).
func IsCredentialArtifactPath(rel string) bool {
	p := strings.ToLower(filepath.ToSlash(rel))
	for strings.HasPrefix(p, "./") {
		p = strings.TrimPrefix(p, "./")
	}
	p = strings.TrimPrefix(p, "/")
	base := path.Base(p)
	switch {
	case base == ".env" || strings.HasPrefix(base, ".env."):
		return true
	case base == "auth.json" || base == ".credentials.json" || base == "credentials.json" || base == ".netrc":
		return true
	case strings.HasSuffix(base, ".pem") || strings.HasSuffix(base, ".key") || strings.HasPrefix(base, "id_rsa") || strings.HasPrefix(base, "id_ed25519"):
		return true
	case strings.Contains(p, "/.ssh/") || strings.HasPrefix(p, ".ssh/"):
		return true
	}
	return false
}

// CaptureSandboxCheckpoint archives workspaceDir (under "workspace/") and
// optional nativeSessionDir (under "native/") into a deterministic gzip-level-4
// tar archive. Strips all credential files, blocks symlink escapes & cycles,
// enforces CheckpointLimits, and returns the archive bytes + SHA-256 ref.
func CaptureSandboxCheckpoint(workspaceDir, nativeSessionDir string, limits CheckpointLimits) ([]byte, CheckpointRef, error) {
	lim := limits.normalized()
	var buf bytes.Buffer
	gw, err := gzip.NewWriterLevel(&buf, CheckpointGzipLevel)
	if err != nil {
		return nil, CheckpointRef{}, err
	}
	tw := tar.NewWriter(gw)

	var totalBytes int64
	totalEntries := 0

	addRoot := func(prefix, dir string) error {
		if strings.TrimSpace(dir) == "" {
			return nil
		}
		absDir, err := filepath.Abs(dir)
		if err != nil {
			return err
		}
		info, err := os.Stat(absDir)
		if err != nil || !info.IsDir() {
			return fmt.Errorf("checkpoint root %q is not a directory", dir)
		}
		var paths []string
		if err := filepath.WalkDir(absDir, func(p string, d fs.DirEntry, werr error) error {
			if werr != nil {
				return werr
			}
			if p == absDir {
				return nil
			}
			paths = append(paths, p)
			return nil
		}); err != nil {
			return err
		}
		sort.Strings(paths)

		for _, full := range paths {
			rel, err := filepath.Rel(absDir, full)
			if err != nil {
				return err
			}
			slashRel := filepath.ToSlash(rel)
			// AG-14 invariant: NEVER pack login/credential artifacts into a checkpoint.
			if IsCredentialArtifactPath(slashRel) {
				continue
			}
			archiveName := prefix + "/" + slashRel
			if err := validateCheckpointMemberName(archiveName); err != nil {
				return err
			}
			fi, err := os.Lstat(full)
			if err != nil {
				return err
			}
			totalEntries++
			if totalEntries > lim.MaxEntries {
				return fmt.Errorf("%w: entries > %d", ErrCheckpointLimitExceeded, lim.MaxEntries)
			}

			switch {
			case fi.Mode()&os.ModeSymlink != 0:
				target, err := os.Readlink(full)
				if err != nil {
					return err
				}
				if err := validateSymlinkTarget(archiveName, target); err != nil {
					return err
				}
				hdr := &tar.Header{
					Name:     archiveName,
					Typeflag: tar.TypeSymlink,
					Linkname: filepath.ToSlash(target),
					Mode:     0o777,
				}
				if err := tw.WriteHeader(hdr); err != nil {
					return err
				}
			case fi.IsDir():
				hdr := &tar.Header{
					Name:     archiveName + "/",
					Typeflag: tar.TypeDir,
					Mode:     int64(fi.Mode().Perm()),
				}
				if err := tw.WriteHeader(hdr); err != nil {
					return err
				}
			case fi.Mode().IsRegular():
				totalBytes += fi.Size()
				if totalBytes > lim.MaxBytes {
					return fmt.Errorf("%w: bytes > %d", ErrCheckpointLimitExceeded, lim.MaxBytes)
				}
				hdr := &tar.Header{
					Name:     archiveName,
					Typeflag: tar.TypeReg,
					Size:     fi.Size(),
					Mode:     int64(fi.Mode().Perm()),
				}
				if err := tw.WriteHeader(hdr); err != nil {
					return err
				}
				f, err := os.Open(full)
				if err != nil {
					return err
				}
				_, copyErr := io.Copy(tw, io.LimitReader(f, fi.Size()))
				_ = f.Close()
				if copyErr != nil {
					return copyErr
				}
			}
		}
		return nil
	}

	if err := addRoot("workspace", workspaceDir); err != nil {
		return nil, CheckpointRef{}, err
	}
	if err := addRoot("native", nativeSessionDir); err != nil {
		return nil, CheckpointRef{}, err
	}
	if err := tw.Close(); err != nil {
		return nil, CheckpointRef{}, err
	}
	if err := gw.Close(); err != nil {
		return nil, CheckpointRef{}, err
	}
	raw := buf.Bytes()
	sum := sha256.Sum256(raw)
	ref := CheckpointRef{
		SHA256: hex.EncodeToString(sum[:]),
		Size:   int64(len(raw)),
	}
	// Self-verify link graph & digest before publishing.
	if err := ValidateCheckpointArchive(raw, ref.SHA256, lim); err != nil {
		return nil, CheckpointRef{}, err
	}
	return raw, ref, nil
}

// ValidateCheckpointArchive verifies digest, limits, member path safety, and
// the full symlink graph (no root escape, no >40-hop cycle) before extraction (AG-13).
func ValidateCheckpointArchive(archive []byte, expectedSHA256 string, limits CheckpointLimits) error {
	lim := limits.normalized()
	if expectedSHA256 != "" {
		sum := sha256.Sum256(archive)
		if !strings.EqualFold(hex.EncodeToString(sum[:]), strings.TrimSpace(expectedSHA256)) {
			return ErrCheckpointCorruptDigest
		}
	}
	gr, err := gzip.NewReader(bytes.NewReader(archive))
	if err != nil {
		return err
	}
	defer gr.Close()
	tr := tar.NewReader(gr)

	members := map[string]*tar.Header{}
	var totalBytes int64
	entries := 0
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		entries++
		if entries > lim.MaxEntries {
			return fmt.Errorf("%w: entries > %d", ErrCheckpointLimitExceeded, lim.MaxEntries)
		}
		cleanName := strings.TrimSuffix(hdr.Name, "/")
		if err := validateCheckpointMemberName(cleanName); err != nil {
			return err
		}
		if hdr.Typeflag == tar.TypeLink {
			return fmt.Errorf("%w: hardlinks not allowed (%s)", ErrCheckpointUnsafePath, cleanName)
		}
		if hdr.Typeflag == tar.TypeSymlink {
			if err := validateSymlinkTarget(cleanName, hdr.Linkname); err != nil {
				return err
			}
		}
		if hdr.Typeflag == tar.TypeReg {
			if hdr.Size < 0 {
				return ErrCheckpointUnsafePath
			}
			totalBytes += hdr.Size
			if totalBytes > lim.MaxBytes {
				return fmt.Errorf("%w: bytes > %d", ErrCheckpointLimitExceeded, lim.MaxBytes)
			}
		}
		cp := *hdr
		members[cleanName] = &cp
	}
	return validateCheckpointSymlinkGraph(members)
}

// RestoreSandboxCheckpoint validates and extracts a verified archive into
// workspaceDir (from "workspace/") and nativeSessionDir (from "native/").
func RestoreSandboxCheckpoint(archive []byte, expectedSHA256, workspaceDir, nativeSessionDir string, limits CheckpointLimits) error {
	lim := limits.normalized()
	if err := ValidateCheckpointArchive(archive, expectedSHA256, lim); err != nil {
		return err
	}
	gr, err := gzip.NewReader(bytes.NewReader(archive))
	if err != nil {
		return err
	}
	defer gr.Close()
	tr := tar.NewReader(gr)

	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		cleanName := strings.TrimSuffix(hdr.Name, "/")
		var dstRoot, sub string
		if rest, ok := strings.CutPrefix(cleanName, "workspace/"); ok {
			dstRoot, sub = workspaceDir, rest
		} else if rest, ok := strings.CutPrefix(cleanName, "native/"); ok {
			if nativeSessionDir == "" {
				continue
			}
			dstRoot, sub = nativeSessionDir, rest
		} else {
			continue
		}
		target := filepath.Join(dstRoot, filepath.FromSlash(sub))
		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			f, err := os.OpenFile(target, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, os.FileMode(hdr.Mode)&0o777)
			if err != nil {
				return err
			}
			_, cerr := io.Copy(f, io.LimitReader(tr, hdr.Size))
			_ = f.Close()
			if cerr != nil {
				return cerr
			}
		case tar.TypeSymlink:
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			_ = os.Remove(target)
			if err := os.Symlink(filepath.FromSlash(hdr.Linkname), target); err != nil {
				return err
			}
		}
	}
	return nil
}

func validateCheckpointMemberName(name string) error {
	if name == "" || strings.Contains(name, "\\") || strings.ContainsRune(name, 0) || strings.HasPrefix(name, "/") {
		return fmt.Errorf("%w: %q", ErrCheckpointUnsafePath, name)
	}
	parts := strings.Split(name, "/")
	for _, seg := range parts {
		if seg == "" || seg == "." || seg == ".." {
			return fmt.Errorf("%w: %q", ErrCheckpointUnsafePath, name)
		}
	}
	if parts[0] != "workspace" && parts[0] != "native" {
		return fmt.Errorf("%w: outside declared roots (%q)", ErrCheckpointUnsafePath, name)
	}
	return nil
}

func validateSymlinkTarget(memberName, target string) error {
	if target == "" || strings.Contains(target, "\\") || strings.ContainsRune(target, 0) {
		return fmt.Errorf("%w: %s -> %q", ErrCheckpointSymlinkEscape, memberName, target)
	}
	// Reject absolute symlink targets outright (cannot point to host /etc/passwd, etc.).
	if strings.HasPrefix(target, "/") || filepath.IsAbs(target) {
		return fmt.Errorf("%w: absolute target %s -> %q", ErrCheckpointSymlinkEscape, memberName, target)
	}
	root := strings.SplitN(memberName, "/", 2)[0]
	joined := path.Clean(path.Join(path.Dir(memberName), target))
	if joined == "." || joined == ".." || strings.HasPrefix(joined, "../") || strings.SplitN(joined, "/", 2)[0] != root {
		return fmt.Errorf("%w: %s -> %q escapes %s", ErrCheckpointSymlinkEscape, memberName, target, root)
	}
	return nil
}

func validateCheckpointSymlinkGraph(members map[string]*tar.Header) error {
	for name, hdr := range members {
		if hdr.Typeflag != tar.TypeSymlink {
			continue
		}
		root := strings.SplitN(name, "/", 2)[0]
		pending := append(strings.Split(path.Dir(name), "/"), strings.Split(hdr.Linkname, "/")...)
		var resolved []string
		hops := 0
		for len(pending) > 0 {
			part := pending[0]
			pending = pending[1:]
			if part == "" || part == "." {
				continue
			}
			if part == ".." {
				if len(resolved) <= 1 {
					return fmt.Errorf("%w: chain escapes root from %s", ErrCheckpointSymlinkEscape, name)
				}
				resolved = resolved[:len(resolved)-1]
				continue
			}
			resolved = append(resolved, part)
			if resolved[0] != root {
				return fmt.Errorf("%w: chain crosses root from %s", ErrCheckpointSymlinkEscape, name)
			}
			curPath := strings.Join(resolved, "/")
			if next, ok := members[curPath]; ok && next.Typeflag == tar.TypeSymlink {
				hops++
				if hops > maxSymlinkHops {
					return fmt.Errorf("%w: >%d symlink hops from %s", ErrCheckpointSymlinkCycle, maxSymlinkHops, name)
				}
				resolved = resolved[:len(resolved)-1]
				pending = append(strings.Split(next.Linkname, "/"), pending...)
			}
		}
	}
	return nil
}
