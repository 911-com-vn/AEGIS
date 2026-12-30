package worker

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/jackc/pgx/v5"
	"github.com/aegis/aegis/internal/pgpoolcfg"
	"github.com/jackc/pgx/v5/pgxpool"
)

// BrokerCallTrace is one lightweight outbound call recorded by the Egress
// Broker (F17 §8.2.1 #5, F17-Δ1). It deliberately carries NO secret, request
// or response body, headers, query string or URL path: only host, verb,
// status, duration and the blocked decision, for run History timelines.
type BrokerCallTrace struct {
	ID          string    `json:"id"`
	WorkspaceID string    `json:"workspace_id"`
	RunID       string    `json:"run_id"`
	StageRunID  string    `json:"stage_run_id,omitempty"`
	TargetHost  string    `json:"target_host"`
	Method      string    `json:"method"`
	StatusCode  int       `json:"status_code"`
	DurationMS  int       `json:"duration_ms"`
	Blocked     bool      `json:"blocked"`
	CreatedAt   time.Time `json:"created_at"`
}

// ErrBrokerTraceInvalid is returned for malformed trace records.
var ErrBrokerTraceInvalid = errors.New("broker_trace_invalid")

// BrokerTraceStore is the persistence seam for outbound broker calls.
type BrokerTraceStore interface {
	RecordBrokerCall(ctx context.Context, t BrokerCallTrace) (BrokerCallTrace, error)
	ListByRun(ctx context.Context, workspaceID, runID string) ([]BrokerCallTrace, error)
}

// RunWorkspaceLookup resolves the owning workspace of a run id so the HTTP
// handler can enforce workspace scope (404 on cross-workspace access).
type RunWorkspaceLookup interface {
	LookupRunWorkspace(ctx context.Context, runID string) (string, error)
}

// SanitizeBrokerTarget strips scheme, userinfo, path, query and fragment so a
// credential-bearing URL can never be persisted in the trace ledger.
func SanitizeBrokerTarget(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if strings.Contains(s, "://") {
		if u, err := url.Parse(s); err == nil && u.Host != "" {
			s = u.Host
		} else {
			// Fail closed on unparsable URLs rather than storing raw secrets.
			return ""
		}
	}
	if at := strings.LastIndex(s, "@"); at >= 0 {
		s = s[at+1:]
	}
	if idx := strings.IndexAny(s, "/?#"); idx >= 0 {
		s = s[:idx]
	}
	s = strings.TrimSpace(s)
	if len(s) > 255 {
		s = s[:255]
	}
	for _, r := range s {
		if unicode.IsControl(r) {
			return ""
		}
	}
	return s
}

func sanitizeBrokerMethod(raw string) string {
	s := strings.ToUpper(strings.TrimSpace(raw))
	if len(s) > 32 || s == "" {
		return ""
	}
	for _, r := range s {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '.' && r != '_' && r != '-' && r != '/' {
			return ""
		}
	}
	return s
}

func normalizeBrokerTrace(t BrokerCallTrace, now time.Time) (BrokerCallTrace, error) {
	if strings.TrimSpace(t.WorkspaceID) == "" || strings.TrimSpace(t.RunID) == "" {
		return BrokerCallTrace{}, fmt.Errorf("%w: workspace_id and run_id are required", ErrBrokerTraceInvalid)
	}
	host := SanitizeBrokerTarget(t.TargetHost)
	if host == "" {
		return BrokerCallTrace{}, fmt.Errorf("%w: invalid target_host", ErrBrokerTraceInvalid)
	}
	method := sanitizeBrokerMethod(t.Method)
	if method == "" {
		return BrokerCallTrace{}, fmt.Errorf("%w: invalid method", ErrBrokerTraceInvalid)
	}
	if t.StatusCode < 0 || t.DurationMS < 0 {
		return BrokerCallTrace{}, fmt.Errorf("%w: negative status_code or duration_ms", ErrBrokerTraceInvalid)
	}
	t.TargetHost, t.Method = host, method
	if t.ID == "" {
		id, err := newWorkerID("btr_")
		if err != nil {
			return BrokerCallTrace{}, err
		}
		t.ID = id
	}
	if t.CreatedAt.IsZero() {
		t.CreatedAt = now.UTC()
	} else {
		t.CreatedAt = t.CreatedAt.UTC()
	}
	return t, nil
}

func sortBrokerTraces(out []BrokerCallTrace) {
	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.Before(out[j].CreatedAt)
		}
		return out[i].ID < out[j].ID
	})
}

// MemoryBrokerTraceStore is the deterministic in-memory BrokerTraceStore.
type MemoryBrokerTraceStore struct {
	mu    sync.Mutex
	items map[string]BrokerCallTrace
	order []string
	now   func() time.Time
}

func NewMemoryBrokerTraceStore() *MemoryBrokerTraceStore {
	return &MemoryBrokerTraceStore{items: map[string]BrokerCallTrace{}, now: time.Now}
}

func (s *MemoryBrokerTraceStore) RecordBrokerCall(_ context.Context, t BrokerCallTrace) (BrokerCallTrace, error) {
	now := time.Now().UTC()
	if s.now != nil {
		now = s.now().UTC()
	}
	t, err := normalizeBrokerTrace(t, now)
	if err != nil {
		return BrokerCallTrace{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.items[t.ID]; !ok {
		s.order = append(s.order, t.ID)
	}
	s.items[t.ID] = t
	return t, nil
}

func (s *MemoryBrokerTraceStore) ListByRun(_ context.Context, workspaceID, runID string) ([]BrokerCallTrace, error) {
	if runID == "" {
		return nil, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []BrokerCallTrace{}
	for _, id := range s.order {
		t := s.items[id]
		if t.RunID != runID || (workspaceID != "" && t.WorkspaceID != workspaceID) {
			continue
		}
		out = append(out, t)
	}
	sortBrokerTraces(out)
	return out, nil
}

func (s *MemoryBrokerTraceStore) LookupRunWorkspace(_ context.Context, runID string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, id := range s.order {
		if s.items[id].RunID == runID {
			return s.items[id].WorkspaceID, nil
		}
	}
	return "", ErrNotFound
}

// PostgresBrokerTraceStore persists traces in 0022.broker_call_traces.
type PostgresBrokerTraceStore struct {
	pool *pgxpool.Pool
}

func NewPostgresBrokerTraceStore(pool *pgxpool.Pool) *PostgresBrokerTraceStore {
	return &PostgresBrokerTraceStore{pool: pool}
}

// NewPostgresBrokerTraceStoreFromEnv opens a trace store from AEGIS_PG_DSN when
// configured; nil + nil when unset. Lets the route mount without changing
// shared gateway wiring.
func NewPostgresBrokerTraceStoreFromEnv() (BrokerTraceStore, error) {
	dsn := strings.TrimSpace(os.Getenv("AEGIS_PG_DSN"))
	if dsn == "" {
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	pool, err := pgpoolcfg.NewPool(ctx, dsn, pgpoolcfg.DefaultStoreMaxConns, "AEGIS_PG_STORE_MAX_CONNS")
	if err != nil {
		return nil, err
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, err
	}
	return NewPostgresBrokerTraceStore(pool), nil
}

const brokerTraceCols = `id, workspace_id, run_id, COALESCE(stage_run_id, ''),
	target_host, method, status_code, duration_ms, blocked, created_at`

func (s *PostgresBrokerTraceStore) RecordBrokerCall(ctx context.Context, t BrokerCallTrace) (BrokerCallTrace, error) {
	if s.pool == nil {
		return BrokerCallTrace{}, fmt.Errorf("%w: database pool is nil", ErrBrokerTraceInvalid)
	}
	t, err := normalizeBrokerTrace(t, time.Now())
	if err != nil {
		return BrokerCallTrace{}, err
	}
	var stage any
	if t.StageRunID != "" {
		stage = t.StageRunID
	}
	return scanBrokerTrace(s.pool.QueryRow(ctx, `
		INSERT INTO broker_call_traces
		  (id, workspace_id, run_id, stage_run_id, target_host, method,
		   status_code, duration_ms, blocked, created_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)
		RETURNING `+brokerTraceCols,
		t.ID, t.WorkspaceID, t.RunID, stage, t.TargetHost, t.Method,
		t.StatusCode, t.DurationMS, t.Blocked, t.CreatedAt))
}

func (s *PostgresBrokerTraceStore) ListByRun(ctx context.Context, workspaceID, runID string) ([]BrokerCallTrace, error) {
	if s.pool == nil || runID == "" {
		return []BrokerCallTrace{}, nil
	}
	var (
		rows pgx.Rows
		err  error
	)
	if workspaceID != "" {
		rows, err = s.pool.Query(ctx, `SELECT `+brokerTraceCols+` FROM broker_call_traces
			WHERE run_id = $1 AND workspace_id = $2
			ORDER BY created_at ASC, id ASC`, runID, workspaceID)
	} else {
		rows, err = s.pool.Query(ctx, `SELECT `+brokerTraceCols+` FROM broker_call_traces
			WHERE run_id = $1
			ORDER BY created_at ASC, id ASC`, runID)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []BrokerCallTrace{}
	for rows.Next() {
		t, serr := scanBrokerTrace(rows)
		if serr != nil {
			return nil, serr
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *PostgresBrokerTraceStore) LookupRunWorkspace(ctx context.Context, runID string) (string, error) {
	if s.pool == nil || runID == "" {
		return "", ErrNotFound
	}
	var ws string
	err := s.pool.QueryRow(ctx, `
		SELECT wi.workspace_id FROM worker_invocations inv
		JOIN work_items wi ON wi.id = inv.work_item_id
		WHERE inv.run_id = $1 LIMIT 1`, runID).Scan(&ws)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrNotFound
	}
	return ws, err
}

func scanBrokerTrace(row interface{ Scan(...any) error }) (BrokerCallTrace, error) {
	var t BrokerCallTrace
	if err := row.Scan(&t.ID, &t.WorkspaceID, &t.RunID, &t.StageRunID,
		&t.TargetHost, &t.Method, &t.StatusCode, &t.DurationMS, &t.Blocked, &t.CreatedAt); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return BrokerCallTrace{}, ErrNotFound
		}
		return BrokerCallTrace{}, err
	}
	return t, nil
}

var (
	_ BrokerTraceStore   = (*MemoryBrokerTraceStore)(nil)
	_ BrokerTraceStore   = (*PostgresBrokerTraceStore)(nil)
	_ RunWorkspaceLookup = (*MemoryBrokerTraceStore)(nil)
	_ RunWorkspaceLookup = (*PostgresBrokerTraceStore)(nil)
)
