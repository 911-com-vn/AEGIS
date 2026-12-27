package router

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"
)

// PreviewTicketStore tracks issued preview ticket JTIs for single-use query
// redemption and cross-replica revocation (F20.1 HA).
type PreviewTicketStore interface {
	Register(ctx context.Context, jti, artID string, ttl time.Duration) error
	// Consume marks the query-parameter ticket as redeemed once (single-use).
	// Returns false when the JTI was already consumed.
	Consume(ctx context.Context, jti string) (bool, error)
	Revoke(ctx context.Context, jti string, ttl time.Duration) error
	IsRevoked(ctx context.Context, jti string) (bool, error)
}

var (
	previewStoreMu sync.RWMutex
	previewStore   PreviewTicketStore = NewMemoryPreviewTicketStore()
)

// SetPreviewTicketStore installs the process-wide preview ticket store.
func SetPreviewTicketStore(s PreviewTicketStore) {
	previewStoreMu.Lock()
	defer previewStoreMu.Unlock()
	if s == nil {
		previewStore = NewMemoryPreviewTicketStore()
		return
	}
	previewStore = s
}

func currentPreviewTicketStore() PreviewTicketStore {
	previewStoreMu.RLock()
	defer previewStoreMu.RUnlock()
	return previewStore
}

// MemoryPreviewTicketStore is the single-instance fallback PreviewTicketStore.
type MemoryPreviewTicketStore struct {
	mu       sync.Mutex
	consumed map[string]time.Time
	revoked  map[string]time.Time
}

func NewMemoryPreviewTicketStore() *MemoryPreviewTicketStore {
	return &MemoryPreviewTicketStore{
		consumed: map[string]time.Time{},
		revoked:  map[string]time.Time{},
	}
}

func (m *MemoryPreviewTicketStore) gc(now time.Time) {
	for k, exp := range m.consumed {
		if now.After(exp) {
			delete(m.consumed, k)
		}
	}
	for k, exp := range m.revoked {
		if now.After(exp) {
			delete(m.revoked, k)
		}
	}
}

func (m *MemoryPreviewTicketStore) Register(context.Context, string, string, time.Duration) error {
	return nil
}

func (m *MemoryPreviewTicketStore) Consume(_ context.Context, jti string) (bool, error) {
	if jti == "" {
		return false, nil
	}
	now := time.Now()
	m.mu.Lock()
	defer m.mu.Unlock()
	m.gc(now)
	if _, seen := m.consumed[jti]; seen {
		return false, nil
	}
	m.consumed[jti] = now.Add(maxPreviewTicketTTL)
	return true, nil
}

func (m *MemoryPreviewTicketStore) Revoke(_ context.Context, jti string, ttl time.Duration) error {
	if jti == "" {
		return nil
	}
	if ttl <= 0 {
		ttl = maxPreviewTicketTTL
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.revoked[jti] = time.Now().Add(ttl)
	return nil
}

func (m *MemoryPreviewTicketStore) IsRevoked(_ context.Context, jti string) (bool, error) {
	if jti == "" {
		return false, nil
	}
	now := time.Now()
	m.mu.Lock()
	defer m.mu.Unlock()
	exp, ok := m.revoked[jti]
	if !ok {
		return false, nil
	}
	if now.After(exp) {
		delete(m.revoked, jti)
		return false, nil
	}
	return true, nil
}

// RedisPreviewTicketStore backs PreviewTicketStore on Redis so single-use
// redemption and revocations hold across all gateway replicas.
type RedisPreviewTicketStore struct {
	rdb *redis.Client
}

// NewRedisPreviewTicketStore connects to addr ("host:port" or redis:// URL).
func NewRedisPreviewTicketStore(ctx context.Context, addr string) (*RedisPreviewTicketStore, error) {
	if strings.TrimSpace(addr) == "" {
		return nil, errors.New("preview ticket redis: empty addr")
	}
	var opts *redis.Options
	var err error
	if strings.Contains(addr, "://") {
		opts, err = redis.ParseURL(addr)
	} else {
		opts = &redis.Options{Addr: addr}
	}
	if err != nil {
		return nil, fmt.Errorf("preview ticket redis: parse: %w", err)
	}
	rdb := redis.NewClient(opts)
	if err := rdb.Ping(ctx).Err(); err != nil {
		_ = rdb.Close()
		return nil, fmt.Errorf("preview ticket redis: ping: %w", err)
	}
	return &RedisPreviewTicketStore{rdb: rdb}, nil
}

func (r *RedisPreviewTicketStore) Close() error { return r.rdb.Close() }

func (r *RedisPreviewTicketStore) Register(ctx context.Context, jti, artID string, ttl time.Duration) error {
	if ttl <= 0 {
		ttl = DefaultPreviewTicketTTL
	}
	return r.rdb.Set(ctx, "aegis:preview:issued:"+jti, artID, ttl).Err()
}

func (r *RedisPreviewTicketStore) Consume(ctx context.Context, jti string) (bool, error) {
	return r.rdb.SetNX(ctx, "aegis:preview:used:"+jti, 1, maxPreviewTicketTTL).Result()
}

func (r *RedisPreviewTicketStore) Revoke(ctx context.Context, jti string, ttl time.Duration) error {
	if ttl <= 0 {
		ttl = maxPreviewTicketTTL
	}
	return r.rdb.Set(ctx, "aegis:preview:revoked:"+jti, 1, ttl).Err()
}

func (r *RedisPreviewTicketStore) IsRevoked(ctx context.Context, jti string) (bool, error) {
	n, err := r.rdb.Exists(ctx, "aegis:preview:revoked:"+jti).Result()
	return n > 0, err
}
