package backups

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// MemoryBlobStore is the deterministic in-memory BlobStore.
type MemoryBlobStore struct {
	mu    sync.Mutex
	blobs map[string][]byte
}

func NewMemoryBlobStore() *MemoryBlobStore { return &MemoryBlobStore{blobs: map[string][]byte{}} }

func (s *MemoryBlobStore) Put(_ context.Context, key string, payload []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.blobs[key] = append([]byte(nil), payload...)
	return nil
}

func (s *MemoryBlobStore) Get(_ context.Context, key string) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.blobs[key]
	if !ok {
		return nil, ErrNotFound
	}
	return append([]byte(nil), v...), nil
}

// MemorySnapshotStore is the deterministic in-memory SnapshotStore.
type MemorySnapshotStore struct {
	mu   sync.Mutex
	rows map[string]Snapshot
	now  func() time.Time
}

func NewMemorySnapshotStore() *MemorySnapshotStore {
	return &MemorySnapshotStore{rows: map[string]Snapshot{}, now: time.Now}
}

func (s *MemorySnapshotStore) Create(_ context.Context, sn Snapshot) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.rows[sn.ID]; ok {
		return ErrInvalidInput
	}
	if sn.CreatedAt.IsZero() && s.now != nil {
		sn.CreatedAt = s.now().UTC()
	}
	s.rows[sn.ID] = sn
	return nil
}

func (s *MemorySnapshotStore) Get(_ context.Context, ws, id string) (Snapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sn, ok := s.rows[id]
	if !ok || sn.WorkspaceID != ws {
		return Snapshot{}, ErrNotFound
	}
	return sn, nil
}

func (s *MemorySnapshotStore) List(_ context.Context, ws string) ([]Snapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []Snapshot{}
	for _, sn := range s.rows {
		if sn.WorkspaceID == ws {
			out = append(out, sn)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out, nil
}

// FSBlobStore persists snapshot JSONL blobs on disk under dir (production
// default AEGIS_WS_SNAPSHOT_DIR). Keys are sanitized to prevent path traversal.
type FSBlobStore struct{ dir string }

func NewFSBlobStore(dir string) *FSBlobStore { return &FSBlobStore{dir: dir} }

func (s *FSBlobStore) path(key string) (string, error) {
	base := filepath.Base(key)
	if base == "" || base == "." || base == ".." || base != key {
		return "", ErrInvalidInput
	}
	if s.dir == "" {
		return "", ErrInvalidInput
	}
	return filepath.Join(s.dir, base), nil
}

func (s *FSBlobStore) Put(_ context.Context, key string, payload []byte) error {
	p, err := s.path(key)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	return os.WriteFile(p, payload, 0o600)
}

func (s *FSBlobStore) Get(_ context.Context, key string) ([]byte, error) {
	p, err := s.path(key)
	if err != nil {
		return nil, err
	}
	b, err := os.ReadFile(p)
	if errors.Is(err, os.ErrNotExist) {
		return nil, ErrNotFound
	}
	return b, err
}

// PostgresSnapshotStore persists 0023.ws_db_snapshots.
type PostgresSnapshotStore struct{ pool *pgxpool.Pool }

func NewPostgresSnapshotStore(pool *pgxpool.Pool) *PostgresSnapshotStore {
	return &PostgresSnapshotStore{pool: pool}
}

func scanSnapshot(row interface{ Scan(...any) error }) (Snapshot, error) {
	var sn Snapshot
	err := row.Scan(&sn.ID, &sn.WorkspaceID, &sn.Name, &sn.Kind,
		&sn.TableCount, &sn.RecordCount, &sn.StorageKey, &sn.CreatedBy, &sn.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Snapshot{}, ErrNotFound
	}
	return sn, err
}

const selectSnapshotCols = `id, workspace_id, name, kind, table_count, record_count, storage_key, created_by, created_at`

func (s *PostgresSnapshotStore) Create(ctx context.Context, sn Snapshot) error {
	_, err := s.pool.Exec(ctx, `INSERT INTO ws_db_snapshots
		(id, workspace_id, name, kind, table_count, record_count, storage_key, created_by, created_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)`,
		sn.ID, sn.WorkspaceID, sn.Name, sn.Kind, sn.TableCount, sn.RecordCount,
		sn.StorageKey, sn.CreatedBy, sn.CreatedAt)
	return err
}

func (s *PostgresSnapshotStore) Get(ctx context.Context, ws, id string) (Snapshot, error) {
	return scanSnapshot(s.pool.QueryRow(ctx, `SELECT `+selectSnapshotCols+
		` FROM ws_db_snapshots WHERE workspace_id=$1 AND id=$2`, ws, id))
}

func (s *PostgresSnapshotStore) List(ctx context.Context, ws string) ([]Snapshot, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+selectSnapshotCols+
		` FROM ws_db_snapshots WHERE workspace_id=$1 ORDER BY created_at, id`, ws)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Snapshot{}
	for rows.Next() {
		sn, e := scanSnapshot(rows)
		if e != nil {
			return nil, e
		}
		out = append(out, sn)
	}
	return out, rows.Err()
}

// encodeJSONL serializes snapshot data one JSON object per line (F21-D9).
func encodeJSONL(d interface{}) ([]byte, error) {
	b, err := json.Marshal(d)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	buf.Write(b)
	buf.WriteByte('\n')
	return buf.Bytes(), nil
}

func decodeJSONL[T any](payload []byte) (T, error) {
	var out T
	line := bytes.TrimSpace(payload)
	if len(line) == 0 {
		return out, ErrInvalidInput
	}
	err := json.Unmarshal(line, &out)
	return out, err
}
