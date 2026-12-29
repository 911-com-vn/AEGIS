package serviceaccount

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/aegis/aegis/internal/auth"
	"github.com/jackc/pgx/v5"
)

// maxFailures is how many unknown tokens an address may try per minute, as for
// webhooks.
const maxFailures = 120

// Provider accepts the tokens of service accounts besides next's own. Use it only
// on routes behind router.RequireServiceAccountScope or the MCP tool check. A nil
// s is next.
func (s *Store) Provider(next auth.IdentityProvider) auth.IdentityProvider {
	if s == nil {
		return next
	}
	return &provider{store: s, next: next, failed: map[string]int{}}
}

type provider struct {
	store *Store
	next  auth.IdentityProvider

	mu     sync.Mutex
	minute int64
	failed map[string]int
}

func (p *provider) failures(ip string, add int) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	if m := time.Now().Unix() / 60; m != p.minute {
		p.minute = m
		clear(p.failed)
	}
	if add > 0 {
		p.failed[ip] += add
	}
	return p.failed[ip]
}

func (p *provider) Verify(ctx context.Context, raw string) (auth.Principal, error) {
	if !strings.HasPrefix(raw, auth.ServiceTokenPrefix) {
		return p.next.Verify(ctx, raw)
	}
	ip := auth.ClientIP(ctx)
	if p.failures(ip, 0) >= maxFailures {
		return auth.Principal{}, auth.ErrTooManyAttempts
	}
	who, err := p.store.verify(ctx, raw)
	if errors.Is(err, auth.ErrTokenInvalid) {
		p.failures(ip, 1)
	}
	return who, err
}

// verify looks the token up by its hash, so timing tells nothing about a token
// that exists.
func (s *Store) verify(ctx context.Context, raw string) (auth.Principal, error) {
	var tokenID, accountID string
	var expires time.Time
	var revoked *time.Time
	err := s.Pool.QueryRow(ctx, `SELECT id, account_id, expires_at, revoked_at FROM service_account_tokens WHERE token_hash = $1`, hashToken(raw)).
		Scan(&tokenID, &accountID, &expires, &revoked)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && revoked != nil {
		return auth.Principal{}, auth.ErrTokenInvalid
	}
	if err != nil {
		return auth.Principal{}, err
	}
	if !expires.After(s.now()) {
		return auth.Principal{}, auth.ErrTokenExpired
	}
	who, why, err := s.Principal(ctx, accountID)
	if err != nil {
		return auth.Principal{}, err
	}
	if why != "" {
		return auth.Principal{}, fmt.Errorf("%w: %s", auth.ErrTokenExpired, why)
	}
	who.ExpiresAt = expires
	if tag, err := s.Pool.Exec(ctx, `UPDATE service_account_tokens SET last_used_at = NOW() WHERE id = $1 AND (last_used_at IS NULL OR last_used_at < NOW() - INTERVAL '1 minute')`, tokenID); err == nil && tag.RowsAffected() > 0 {
		_ = s.Used(ctx, accountID)
	}
	return who, nil
}
