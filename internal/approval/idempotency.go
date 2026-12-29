package approval

import (
    "context"
    "errors"
    "sync"
    "time"
)

// IdempotencyStore caches (key, response) pairs for 24h (F5 design D6).
type IdempotencyStore interface {
    Put(ctx context.Context, key string, body []byte, status int) error
    Get(ctx context.Context, key string) (body []byte, status int, ok bool)
}

// IdempotencyClaimer is an IdempotencyStore that several gateways share. With it
// only one of several requests that arrive together with a key does the work.
type IdempotencyClaimer interface {
    IdempotencyStore
    Begin(ctx context.Context, key string) (first bool, err error)
    // Abandon lets another try after a request that failed.
    Abandon(ctx context.Context, key string)
}

// NewInMemoryStore returns a dev-mode IdempotencyStore backed by sync.Map
// with the given TTL. With a database, idempotency.PostgresResponses is used.
func NewInMemoryStore(ttl time.Duration) IdempotencyStore {
    return &inMemoryStore{ttl: ttl, m: map[string]inMemEntry{}}
}

type inMemEntry struct {
    body      []byte
    status    int
    expiresAt time.Time
}

type inMemoryStore struct {
    mu  sync.Mutex
    m   map[string]inMemEntry
    ttl time.Duration
}

func (s *inMemoryStore) Put(_ context.Context, key string, body []byte, status int) error {
    s.mu.Lock()
    defer s.mu.Unlock()
    s.m[key] = inMemEntry{body: body, status: status, expiresAt: time.Now().Add(s.ttl)}
    return nil
}

func (s *inMemoryStore) Get(_ context.Context, key string) ([]byte, int, bool) {
    s.mu.Lock()
    defer s.mu.Unlock()
    e, ok := s.m[key]
    if !ok {
        return nil, 0, false
    }
    if time.Now().After(e.expiresAt) {
        delete(s.m, key)
        return nil, 0, false
    }
    return e.body, e.status, true
}


// ErrNoRedis is returned by NewRedisStore when no Redis is configured.
var ErrNoRedis = errors.New("idempotency: no Redis configured")

// NewRedisStore is a stand-in that keeps the answers in memory. Gateways share
// them through Postgres instead (idempotency.PostgresResponses).
func NewRedisStore(dsn string, ttl time.Duration) (IdempotencyStore, error) {
    if dsn == "" {
        return nil, ErrNoRedis
    }
    return NewInMemoryStore(ttl), nil
}
