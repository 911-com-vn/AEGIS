package idempotency

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// RunKeys maps the idempotency key of a request to the run that it started.
type RunKeys interface {
	// Reserve claims the key for runID. If another run has it, that one is
	// returned; "" means that nobody can tell.
	Reserve(workspaceID, key, runID string) (existing string, created bool)
	// Keep makes the claim last, now that the run is queued.
	Keep(workspaceID, key, runID string)
	Release(workspaceID, key, runID string)
	Get(workspaceID, key string) (runID string, ok bool)
}

const (
	keepFor = 24 * time.Hour
	// pendingFor is how long a claim lasts that nobody confirmed: the gateway
	// that made it may have stopped before it did the work.
	pendingFor  = 2 * time.Minute
	callTimeout = 5 * time.Second
)

// Claims are keys that all gateways on one database share (0079).
type Claims struct{ Pool *pgxpool.Pool }

// Claim takes key until ttl has passed. If somebody has it, the value they gave
// is returned.
func (c Claims) Claim(ctx context.Context, key, value string, ttl time.Duration) (existing string, created bool, err error) {
	for range 3 {
		err = c.Pool.QueryRow(ctx, `INSERT INTO shared_claims AS c (key, value, expires_at) VALUES ($1, $2, now() + $3::interval)
			ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, expires_at = EXCLUDED.expires_at WHERE c.expires_at <= now()
			RETURNING value`, key, value, ttl).Scan(&existing)
		if err == nil {
			return existing, true, nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return "", false, err
		}
		if existing, err = c.Get(ctx, key); !errors.Is(err, pgx.ErrNoRows) {
			return existing, false, err
		}
		// Released in between.
	}
	return "", false, err
}

// Get returns the value of a claim, or pgx.ErrNoRows.
func (c Claims) Get(ctx context.Context, key string) (value string, err error) {
	err = c.Pool.QueryRow(ctx, `SELECT value FROM shared_claims WHERE key = $1 AND expires_at > now()`, key).Scan(&value)
	return value, err
}

// Set gives a claim another value and lifetime, whoever has it.
func (c Claims) Set(ctx context.Context, key, value string, ttl time.Duration) error {
	_, err := c.Pool.Exec(ctx, `INSERT INTO shared_claims (key, value, expires_at) VALUES ($1, $2, now() + $3::interval)
		ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, expires_at = EXCLUDED.expires_at`, key, value, ttl)
	return err
}

// Release gives up a claim if it still has this value.
func (c Claims) Release(ctx context.Context, key, value string) error {
	_, err := c.Pool.Exec(ctx, `DELETE FROM shared_claims WHERE key = $1 AND value = $2`, key, value)
	return err
}

// Prune removes expired claims.
func (c Claims) Prune(ctx context.Context) error {
	_, err := c.Pool.Exec(ctx, `DELETE FROM shared_claims WHERE expires_at <= now()`)
	return err
}

// PostgresRunKeys is RunKeys for several gateways.
type PostgresRunKeys struct{ Claims }

func runKey(workspaceID, k string) string { return "run:" + key(workspaceID, k) }

func (s PostgresRunKeys) Reserve(workspaceID, k, runID string) (string, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), callTimeout)
	defer cancel()
	existing, created, err := s.Claim(ctx, runKey(workspaceID, k), runID, pendingFor)
	if err != nil {
		log.Printf("idempotency: %v", err)
		return "", false
	}
	return existing, created
}

func (s PostgresRunKeys) Keep(workspaceID, k, runID string) {
	ctx, cancel := context.WithTimeout(context.Background(), callTimeout)
	defer cancel()
	if err := s.Set(ctx, runKey(workspaceID, k), runID, keepFor); err != nil {
		log.Printf("idempotency: %v", err)
	}
}

func (s PostgresRunKeys) Release(workspaceID, k, runID string) {
	ctx, cancel := context.WithTimeout(context.Background(), callTimeout)
	defer cancel()
	if err := s.Claims.Release(ctx, runKey(workspaceID, k), runID); err != nil {
		log.Printf("idempotency: %v", err)
	}
}

func (s PostgresRunKeys) Get(workspaceID, k string) (string, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), callTimeout)
	defer cancel()
	runID, err := s.Claims.Get(ctx, runKey(workspaceID, k))
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		log.Printf("idempotency: %v", err)
	}
	return runID, err == nil
}

// PostgresResponses keeps the answers to approval requests for several gateways
// (approval.IdempotencyStore and approval.IdempotencyClaimer).
type PostgresResponses struct{ Claims }

// Put keeps an answer.
func (s PostgresResponses) Put(ctx context.Context, k string, body []byte, status int) error {
	value, err := json.Marshal([]string{strconv.Itoa(status), string(body)})
	if err != nil {
		return err
	}
	return s.Set(ctx, responseKey(k), string(value), keepFor)
}

// Get returns a kept answer. ok is false while the request is being worked on.
func (s PostgresResponses) Get(ctx context.Context, k string) (body []byte, status int, ok bool) {
	value, err := s.Claims.Get(ctx, responseKey(k))
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		log.Printf("idempotency: %v", err)
	}
	var kept []string
	if json.Unmarshal([]byte(value), &kept) != nil || len(kept) != 2 {
		return nil, 0, false
	}
	status, _ = strconv.Atoi(kept[0])
	return []byte(kept[1]), status, true
}

// Begin reports whether this caller is the one that works on the request.
func (s PostgresResponses) Begin(ctx context.Context, k string) (bool, error) {
	_, first, err := s.Claim(ctx, responseKey(k), "", pendingFor)
	return first, err
}

// Abandon lets another try after a request that failed.
func (s PostgresResponses) Abandon(ctx context.Context, k string) {
	if err := s.Claims.Release(ctx, responseKey(k), ""); err != nil {
		log.Printf("idempotency: %v", err)
	}
}

// responseKey: the key holds a NUL, which Postgres does not take.
func responseKey(k string) string { return "approval:" + strconv.Quote(k) }
