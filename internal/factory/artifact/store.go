package artifact

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// BlobStore stores immutable content-addressed bytes.
type BlobStore interface {
	Put(ctx context.Context, sha string, data []byte) error
	Get(ctx context.Context, sha string) (io.ReadCloser, error)
	// Delete physically removes the blob (F20-Δ1 hard-delete purge).
	Delete(ctx context.Context, sha string) error
}

// FallbackBlobStore writes to BlobStore and also reads the blobs that were
// stored in Old before it.
type FallbackBlobStore struct {
	BlobStore
	Old BlobStore
}

func (f FallbackBlobStore) Get(ctx context.Context, sha string) (io.ReadCloser, error) {
	r, err := f.BlobStore.Get(ctx, sha)
	if errors.Is(err, ErrNotFound) {
		return f.Old.Get(ctx, sha)
	}
	return r, err
}

func (f FallbackBlobStore) Delete(ctx context.Context, sha string) error {
	return errors.Join(f.BlobStore.Delete(ctx, sha), f.Old.Delete(ctx, sha))
}

// LocalBlobStore stores blobs under <root>/<ab>/<cd>/<sha256> (§6.3).
type LocalBlobStore struct {
	Root string
}

func NewLocalBlobStore(root string) *LocalBlobStore {
	if strings.TrimSpace(root) == "" {
		root = os.Getenv("AEGIS_ARTIFACT_DIR")
	}
	if strings.TrimSpace(root) == "" {
		root = "./data/artifacts"
	}
	return &LocalBlobStore{Root: root}
}

func (s *LocalBlobStore) path(sha string) (string, error) {
	if len(sha) != 64 || !isLowerHex(sha) {
		return "", errors.New("artifact.invalid_sha256")
	}
	return filepath.Join(s.Root, sha[:2], sha[2:4], sha), nil
}

func (s *LocalBlobStore) Put(_ context.Context, sha string, data []byte) error {
	sum := sha256.Sum256(data)
	if hex.EncodeToString(sum[:]) != sha {
		return errors.New("artifact.sha256_mismatch")
	}
	p, err := s.path(sha)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
		return err
	}
	// Content-addressed: never overwrite an existing blob with different bytes.
	if _, err := os.Stat(p); err == nil {
		return nil
	}
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}

func (s *LocalBlobStore) Get(_ context.Context, sha string) (io.ReadCloser, error) {
	p, err := s.path(sha)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(p)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return f, nil
}

func (s *LocalBlobStore) Delete(_ context.Context, sha string) error {
	p, err := s.path(sha)
	if err != nil {
		return err
	}
	if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// MemoryBlobStore is an in-memory BlobStore for dev gateways and tests.
type MemoryBlobStore struct {
	mu    sync.Mutex
	blobs map[string][]byte
}

func NewMemoryBlobStore() *MemoryBlobStore {
	return &MemoryBlobStore{blobs: map[string][]byte{}}
}

func (s *MemoryBlobStore) Put(_ context.Context, sha string, data []byte) error {
	sum := sha256.Sum256(data)
	if hex.EncodeToString(sum[:]) != sha {
		return errors.New("artifact.sha256_mismatch")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.blobs[sha] = append([]byte(nil), data...)
	return nil
}

func (s *MemoryBlobStore) Get(_ context.Context, sha string) (io.ReadCloser, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok := s.blobs[sha]
	if !ok {
		return nil, ErrNotFound
	}
	return io.NopCloser(bytes.NewReader(b)), nil
}

func (s *MemoryBlobStore) Delete(_ context.Context, sha string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.blobs, sha)
	return nil
}

// ArtifactStore persists artifact metadata.
type ArtifactStore interface {
	Create(ctx context.Context, a Artifact) error
	Get(ctx context.Context, id string) (Artifact, error)
	BySHA256(ctx context.Context, factoryID, sha string) (Artifact, error)
	ByIdempotencyKey(ctx context.Context, factoryID, key string) (Artifact, error)
	SaveIdempotencyKey(ctx context.Context, factoryID, key, artifactID string) error
	List(ctx context.Context, f ListFilter) ([]Artifact, string, error)
	Revoke(ctx context.Context, id string, at time.Time) (Artifact, error)
	// Purge sets purged_at in metadata after the blob has been deleted.
	Purge(ctx context.Context, id string, at time.Time) (Artifact, error)
}

// MemoryArtifactStore is the complete in-memory ArtifactStore implementation.
type MemoryArtifactStore struct {
	mu    sync.Mutex
	items map[string]Artifact
	idem  map[string]string // factory|key -> artifact id
}

func NewMemoryArtifactStore() *MemoryArtifactStore {
	return &MemoryArtifactStore{items: map[string]Artifact{}, idem: map[string]string{}}
}

func (s *MemoryArtifactStore) Create(_ context.Context, a Artifact) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.items[a.ID]; ok {
		return fmt.Errorf("duplicate artifact")
	}
	s.items[a.ID] = a
	return nil
}

func (s *MemoryArtifactStore) Get(_ context.Context, id string) (Artifact, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	a, ok := s.items[id]
	if !ok {
		return Artifact{}, ErrNotFound
	}
	return a, nil
}

func (s *MemoryArtifactStore) BySHA256(_ context.Context, factoryID, sha string) (Artifact, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, a := range s.items {
		if a.FactoryID == factoryID && a.SHA256 == sha && a.RevokedAt == nil && a.PurgedAt == nil {
			return a, nil
		}
	}
	return Artifact{}, ErrNotFound
}

func idemKey(factoryID, key string) string { return factoryID + "|" + key }

func (s *MemoryArtifactStore) ByIdempotencyKey(_ context.Context, factoryID, key string) (Artifact, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	id, ok := s.idem[idemKey(factoryID, key)]
	if !ok {
		return Artifact{}, ErrNotFound
	}
	return s.items[id], nil
}

func (s *MemoryArtifactStore) SaveIdempotencyKey(_ context.Context, factoryID, key, artifactID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.idem[idemKey(factoryID, key)] = artifactID
	return nil
}

func (s *MemoryArtifactStore) List(_ context.Context, f ListFilter) ([]Artifact, string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ids := make([]string, 0, len(s.items))
	for id := range s.items {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool {
		a, b := s.items[ids[i]], s.items[ids[j]]
		if !a.CreatedAt.Equal(b.CreatedAt) {
			return a.CreatedAt.After(b.CreatedAt)
		}
		return a.ID < b.ID
	})
	limit := f.Limit
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	out := []Artifact{}
	for _, id := range ids {
		a := s.items[id]
		if a.RevokedAt != nil || a.PurgedAt != nil {
			continue
		}
		if f.FactoryID != "" && a.FactoryID != f.FactoryID {
			continue
		}
		if f.WorkItemID != "" && a.WorkItemID != f.WorkItemID {
			continue
		}
		if f.Kind != "" && a.Kind != f.Kind {
			continue
		}
		if f.Cursor != "" && a.ID >= f.Cursor {
			continue
		}
		out = append(out, a)
		if len(out) >= limit {
			break
		}
	}
	next := ""
	if len(out) == limit {
		next = out[len(out)-1].ID
	}
	return out, next, nil
}

func (s *MemoryArtifactStore) Revoke(_ context.Context, id string, at time.Time) (Artifact, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	a, ok := s.items[id]
	if !ok {
		return Artifact{}, ErrNotFound
	}
	if a.RevokedAt == nil {
		a.RevokedAt = &at
		s.items[id] = a
	}
	return a, nil
}

func (s *MemoryArtifactStore) Purge(_ context.Context, id string, at time.Time) (Artifact, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	a, ok := s.items[id]
	if !ok {
		return Artifact{}, ErrNotFound
	}
	if a.PurgedAt == nil {
		t := at.UTC()
		a.PurgedAt = &t
		s.items[id] = a
	}
	return a, nil
}

// Usage reports the active artifact count and total bytes for a factory (F20-F5).
func (s *MemoryArtifactStore) Usage(_ context.Context, factoryID string) (int, int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	count := 0
	var bytes int64
	for _, a := range s.items {
		if a.FactoryID != factoryID || a.RevokedAt != nil || a.PurgedAt != nil {
			continue
		}
		count++
		bytes += a.SizeBytes
	}
	return count, bytes, nil
}

// CountActiveBySHA counts active artifacts still referencing a blob (F20-F5 GC).
func (s *MemoryArtifactStore) CountActiveBySHA(_ context.Context, sha string) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, a := range s.items {
		if a.SHA256 == sha && a.RevokedAt == nil && a.PurgedAt == nil {
			n++
		}
	}
	return n, nil
}

// Expire marks artifacts past expires_at revoked and returns the newly expired rows.
func (s *MemoryArtifactStore) Expire(_ context.Context, now time.Time) ([]Artifact, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []Artifact{}
	for id, a := range s.items {
		if a.RevokedAt != nil || a.PurgedAt != nil || a.ExpiresAt == nil || a.ExpiresAt.After(now) {
			continue
		}
		t := now.UTC()
		a.RevokedAt = &t
		s.items[id] = a
		out = append(out, a)
	}
	return out, nil
}

func isLowerHex(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}
