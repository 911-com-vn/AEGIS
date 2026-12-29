package router

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/redis/go-redis/v9"
)

// DF-15 / R39: Heartbeat-renewed distributed leases for OAuth token refreshes
// that can outlive a fixed lock timeout (inspired by Dify redis_refresh_lock.py).

const (
	DefaultRefreshLeaseTTL     = 60 * time.Second
	DefaultRefreshLeaseRenew   = 20 * time.Second
	DefaultRefreshLeaseTimeout = 30 * time.Second
)

// ErrRefreshLeaseUnavailable indicates a lease could not be acquired or was lost.
var ErrRefreshLeaseUnavailable = errors.New("oauth_refresh_lease_unavailable")

// RefreshLease represents ownership of one credential refresh slot.
type RefreshLease interface {
	EnsureOwned(ctx context.Context) error
	Release(ctx context.Context) error
}

// RefreshLocker acquires a RefreshLease scoped to (credentialType, workspaceID, credentialID).
type RefreshLocker interface {
	Acquire(ctx context.Context, credentialType, workspaceID, credentialID string) (RefreshLease, error)
}

var (
	redisRenewScript = redis.NewScript(`
if redis.call("GET", KEYS[1]) == ARGV[1] then
  return redis.call("PEXPIRE", KEYS[1], ARGV[2])
else
  return 0
end`)
	redisReleaseScript = redis.NewScript(`
if redis.call("GET", KEYS[1]) == ARGV[1] then
  return redis.call("DEL", KEYS[1])
else
  return 0
end`)
)

// RedisRefreshLocker uses Redis SET NX PX + periodic Lua CAS heartbeat renewal.
type RedisRefreshLocker struct {
	Client  redis.UniversalClient
	TTL     time.Duration
	Renew   time.Duration
	Timeout time.Duration
	Prefix  string
}

func (l *RedisRefreshLocker) Acquire(ctx context.Context, credentialType, workspaceID, credentialID string) (RefreshLease, error) {
	if l == nil || l.Client == nil {
		return nil, ErrRefreshLeaseUnavailable
	}
	ttl := l.TTL
	if ttl <= 0 {
		ttl = DefaultRefreshLeaseTTL
	}
	renew := l.Renew
	if renew <= 0 || renew >= ttl {
		renew = ttl / 3
		if renew <= 0 {
			renew = 100 * time.Millisecond
		}
	}
	wait := l.Timeout
	if wait <= 0 {
		wait = DefaultRefreshLeaseTimeout
	}
	prefix := l.Prefix
	if prefix == "" {
		prefix = "aegis:oauth:refresh:"
	}
	key := fmt.Sprintf("%s%s:%s:%s", prefix, credentialType, workspaceID, credentialID)
	token := randomLeaseToken()

	deadline := time.Now().Add(wait)
	for {
		ok, err := l.Client.SetNX(ctx, key, token, ttl).Result()
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrRefreshLeaseUnavailable, err)
		}
		if ok {
			break
		}
		if time.Now().After(deadline) {
			return nil, ErrRefreshLeaseUnavailable
		}
		select {
		case <-ctx.Done():
			return nil, ErrRefreshLeaseUnavailable
		case <-time.After(100 * time.Millisecond):
		}
	}

	lease := &redisRefreshLease{
		client: l.Client,
		key:    key,
		token:  token,
		ttl:    ttl,
		stopCh: make(chan struct{}),
		doneCh: make(chan struct{}),
	}
	go lease.heartbeat(renew)
	return lease, nil
}

type redisRefreshLease struct {
	client   redis.UniversalClient
	key      string
	token    string
	ttl      time.Duration
	lost     atomic.Bool
	released atomic.Bool
	stopOnce sync.Once
	stopCh   chan struct{}
	doneCh   chan struct{}
}

func (r *redisRefreshLease) heartbeat(interval time.Duration) {
	defer close(r.doneCh)
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-r.stopCh:
			return
		case <-t.C:
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			err := r.EnsureOwned(ctx)
			cancel()
			if err != nil {
				r.lost.Store(true)
				return
			}
		}
	}
}

func (r *redisRefreshLease) EnsureOwned(ctx context.Context) error {
	if r.lost.Load() {
		return ErrRefreshLeaseUnavailable
	}
	res, err := redisRenewScript.Run(ctx, r.client, []string{r.key}, r.token, r.ttl.Milliseconds()).Int64()
	if err != nil || res != 1 {
		r.lost.Store(true)
		return ErrRefreshLeaseUnavailable
	}
	return nil
}

func (r *redisRefreshLease) Release(ctx context.Context) error {
	if !r.released.CompareAndSwap(false, true) {
		return nil
	}
	r.stopOnce.Do(func() { close(r.stopCh) })
	<-r.doneCh
	_, err := redisReleaseScript.Run(ctx, r.client, []string{r.key}, r.token).Result()
	return err
}

// MemoryRefreshLocker provides a single-process RefreshLocker for unit tests
// and single-node dev runs without Redis.
type MemoryRefreshLocker struct {
	mu   sync.Mutex
	held map[string]bool
}

func NewMemoryRefreshLocker() *MemoryRefreshLocker {
	return &MemoryRefreshLocker{held: map[string]bool{}}
}

func (m *MemoryRefreshLocker) Acquire(_ context.Context, credentialType, workspaceID, credentialID string) (RefreshLease, error) {
	key := credentialType + ":" + workspaceID + ":" + credentialID
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.held[key] {
		return nil, ErrRefreshLeaseUnavailable
	}
	m.held[key] = true
	return &memoryRefreshLease{locker: m, key: key}, nil
}

type memoryRefreshLease struct {
	locker   *MemoryRefreshLocker
	key      string
	lost     atomic.Bool
	released atomic.Bool
}

func (l *memoryRefreshLease) EnsureOwned(_ context.Context) error {
	if l.lost.Load() || l.released.Load() {
		return ErrRefreshLeaseUnavailable
	}
	return nil
}

func (l *memoryRefreshLease) Release(_ context.Context) error {
	if !l.released.CompareAndSwap(false, true) {
		return nil
	}
	l.locker.mu.Lock()
	delete(l.locker.held, l.key)
	l.locker.mu.Unlock()
	return nil
}

func randomLeaseToken() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// RefreshWithLease runs fn while holding a heartbeat-renewed lease and verifies
// lease ownership right before committing the returned token.
func (s *OAuthProxyStore) RefreshWithLease(
	ctx context.Context,
	locker RefreshLocker,
	server, accountID string,
	fn func(ctx context.Context) (ProxyOAuthToken, error),
) (ProxyOAuthToken, error) {
	if locker == nil {
		return ProxyOAuthToken{}, ErrRefreshLeaseUnavailable
	}
	lease, err := locker.Acquire(ctx, "oauth", server, accountID)
	if err != nil {
		return ProxyOAuthToken{}, err
	}
	defer func() {
		relCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = lease.Release(relCtx)
	}()

	tok, err := fn(ctx)
	if err != nil {
		return ProxyOAuthToken{}, err
	}
	if err := lease.EnsureOwned(ctx); err != nil {
		return ProxyOAuthToken{}, err
	}
	tok.Server = server
	tok.AccountID = accountID
	s.Put(tok)
	return tok, nil
}
