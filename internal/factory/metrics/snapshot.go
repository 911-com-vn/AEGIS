package metrics

import (
	"context"
	"encoding/json"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Source loads the factory-scoped raw dataset for a window.
type Source interface {
	Load(ctx context.Context, factoryID string, from, to time.Time) (Data, error)
	Config(ctx context.Context, factoryID string) (Config, error)
}

// StaticSource serves an in-memory dataset (dev gateway / tests).
type StaticSource struct {
	Data   Data
	Cfg    Config
}

func (s StaticSource) Load(context.Context, string, time.Time, time.Time) (Data, error) {
	return s.Data, nil
}

func (s StaticSource) Config(context.Context, string) (Config, error) {
	return s.Cfg, nil
}

// Snapshot is one row of metrics_snapshots.
type Snapshot struct {
	ID           string
	WorkspaceID  string
	FactoryID    string
	Granularity  string
	WindowFrom   time.Time
	WindowTo     time.Time
	AsOf         time.Time
	ComputedBy   string
	ComputeMS    int
	Payload      json.RawMessage
}

// SnapshotStore persists computed envelopes by (factory, granularity, from, to).
type SnapshotStore interface {
	Get(ctx context.Context, factoryID, granularity string, from, to time.Time) (Snapshot, error)
	Upsert(ctx context.Context, snap Snapshot) error
	DeleteBefore(ctx context.Context, before time.Time) error
}

// MemorySnapshotStore is the dev/test implementation of SnapshotStore.
type MemorySnapshotStore struct {
	mu     sync.Mutex
	snaps  map[string]Snapshot
}

func NewMemorySnapshotStore() *MemorySnapshotStore {
	return &MemorySnapshotStore{snaps: map[string]Snapshot{}}
}

func snapKey(factoryID, granularity string, from, to time.Time) string {
	return factoryID + "|" + granularity + "|" + from.UTC().Format(time.RFC3339Nano) + "|" + to.UTC().Format(time.RFC3339Nano)
}

func (s *MemorySnapshotStore) Get(_ context.Context, factoryID, granularity string, from, to time.Time) (Snapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	snap, ok := s.snaps[snapKey(factoryID, granularity, from, to)]
	if !ok {
		return Snapshot{}, ErrNotFound
	}
	return snap, nil
}

func (s *MemorySnapshotStore) Upsert(_ context.Context, snap Snapshot) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.snaps[snapKey(snap.FactoryID, snap.Granularity, snap.WindowFrom, snap.WindowTo)] = snap
	return nil
}

func (s *MemorySnapshotStore) DeleteBefore(_ context.Context, before time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for k, v := range s.snaps {
		if v.AsOf.Before(before) {
			delete(s.snaps, k)
		}
	}
	return nil
}

var ErrNotFound = errNotFound{}

type errNotFound struct{}

func (errNotFound) Error() string { return "metrics.snapshot_not_found" }

// PostgresSnapshotStore persists snapshots into metrics_snapshots (0021).
type PostgresSnapshotStore struct {
	pool *pgxpool.Pool
}

func NewPostgresSnapshotStore(pool *pgxpool.Pool) *PostgresSnapshotStore {
	return &PostgresSnapshotStore{pool: pool}
}

func (s *PostgresSnapshotStore) Get(ctx context.Context, factoryID, granularity string, from, to time.Time) (Snapshot, error) {
	var snap Snapshot
	var payload []byte
	err := s.pool.QueryRow(ctx, `SELECT id, workspace_id, factory_id, granularity, window_from, window_to,
		as_of, computed_by, compute_ms, payload FROM metrics_snapshots
		WHERE factory_id=$1 AND granularity=$2 AND window_from=$3 AND window_to=$4`,
		factoryID, granularity, from.UTC(), to.UTC()).Scan(
		&snap.ID, &snap.WorkspaceID, &snap.FactoryID, &snap.Granularity,
		&snap.WindowFrom, &snap.WindowTo, &snap.AsOf, &snap.ComputedBy, &snap.ComputeMS, &payload)
	if err != nil {
		return Snapshot{}, err
	}
	snap.Payload = json.RawMessage(payload)
	return snap, nil
}

func (s *PostgresSnapshotStore) Upsert(ctx context.Context, snap Snapshot) error {
	_, err := s.pool.Exec(ctx, `INSERT INTO metrics_snapshots
		(id, workspace_id, factory_id, granularity, window_from, window_to, as_of,
		 schema_version, payload, computed_by, compute_ms)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11)
		ON CONFLICT (factory_id, granularity, window_from, window_to)
		DO UPDATE SET as_of=EXCLUDED.as_of, payload=EXCLUDED.payload,
		              computed_by=EXCLUDED.computed_by, compute_ms=EXCLUDED.compute_ms`,
		snap.ID, snap.WorkspaceID, snap.FactoryID, snap.Granularity,
		snap.WindowFrom.UTC(), snap.WindowTo.UTC(), snap.AsOf.UTC(), SchemaVersion,
		[]byte(snap.Payload), snap.ComputedBy, snap.ComputeMS)
	return err
}

func (s *PostgresSnapshotStore) DeleteBefore(ctx context.Context, before time.Time) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM metrics_snapshots WHERE created_at < $1`, before)
	return err
}

// Service computes and caches metrics (§5.3).
type Service struct {
	Source   Source
	Snaps    SnapshotStore
	Now      func() time.Time
	IDGen    func() string
	mu       sync.Mutex
	lastRefresh map[string]time.Time
}

func NewService(src Source, snaps SnapshotStore) *Service {
	return &Service{Source: src, Snaps: snaps, lastRefresh: map[string]time.Time{}}
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

// ValidateWindow enforces UTC [from,to), from <= to and <= 366 days.
func ValidateWindow(from, to time.Time, granularity string) error {
	if granularity != "day" && granularity != "week" && granularity != "month" && granularity != "custom" {
		return ErrBadGranularity
	}
	from, to = from.UTC(), to.UTC()
	if from.After(to) {
		return ErrBadRange
	}
	if to.Sub(from) > MaxWindowDays*24*time.Hour {
		return ErrRangeTooLarge
	}
	return nil
}

// Get returns the envelope for [from,to), reusing a fresh snapshot unless
// refresh=true. A refresh within 60s per factory returns ErrRefreshThrottled.
func (s *Service) Get(ctx context.Context, factoryID string, from, to time.Time, granularity string, refresh bool) (Envelope, error) {
	if err := ValidateWindow(from, to, granularity); err != nil {
		return Envelope{}, err
	}
	now := s.now()
	if refresh {
		s.mu.Lock()
		last := s.lastRefresh[factoryID]
		if !last.IsZero() && now.Sub(last) < RefreshThrottle {
			s.mu.Unlock()
			return Envelope{}, ErrRefreshThrottled
		}
		s.lastRefresh[factoryID] = now
		s.mu.Unlock()
	} else if s.Snaps != nil {
		snap, err := s.Snaps.Get(ctx, factoryID, granularity, from.UTC(), to.UTC())
		if err == nil && snap.AsOf.After(now.Add(-SnapshotTTL)) {
			var env Envelope
			if json.Unmarshal(snap.Payload, &env) == nil {
				env.Cached = true
				return env, nil
			}
		}
	}
	if s.Source == nil {
		return Envelope{}, ErrFactoryNotFound
	}
	start := time.Now()
	data, err := s.Source.Load(ctx, factoryID, from, to)
	if err != nil {
		return Envelope{}, err
	}
	cfg, err := s.Source.Config(ctx, factoryID)
	if err != nil {
		return Envelope{}, err
	}
	env := Compute(factoryID, cfg, data, from, to, now, granularity)
	env.Cached = false
	s.mu.Lock()
	s.lastRefresh[factoryID] = now
	s.mu.Unlock()
	computeMS := int(time.Since(start).Milliseconds())
	if s.Snaps != nil {
		payload, merr := json.Marshal(env)
		if merr == nil {
			id := "ms_"
			if s.IDGen != nil {
				id += s.IDGen()
			} else {
				id += NewULID(now)
			}
			_ = s.Snaps.Upsert(ctx, Snapshot{
				ID: id, FactoryID: factoryID, Granularity: granularity,
				WindowFrom: from.UTC(), WindowTo: to.UTC(), AsOf: now,
				ComputedBy: "on_demand", ComputeMS: computeMS, Payload: payload,
			})
		}
	}
	return env, nil
}

// Rollup computes yesterday's day snapshot and the rolling 30-day window for
// one factory (hourly gateway job, no run dispatch).
func (s *Service) Rollup(ctx context.Context, factoryID string) error {
	now := s.now()
	dayStart := time.Date(now.Year(), now.Month(), now.Day()-1, 0, 0, 0, 0, time.UTC)
	_, err := s.Get(ctx, factoryID, dayStart, dayStart.Add(24*time.Hour), "day", false)
	if err != nil {
		return err
	}
	_, err = s.Get(ctx, factoryID, dayStart.Add(-29*24*time.Hour), dayStart.Add(24*time.Hour), "custom", false)
	return err
}
