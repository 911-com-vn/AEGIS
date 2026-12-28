package spendlimit

import (
	"context"
	"errors"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/aegis/aegis/internal/budget"
	"github.com/aegis/aegis/internal/pgpoolcfg"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Store is the persistence seam for spend policies and rolling spend reads.
type Store interface {
	GetPolicy(ctx context.Context, workspaceID string) (Policy, error)
	PutPolicy(ctx context.Context, p Policy, updatedBy string) (Policy, error)
	// SpentTenths reads accumulated spend for one task_budget key (tenths of cents).
	SpentTenths(ctx context.Context, taskID string) (int64, error)
	// SpentSumTenths sums spend for all task_budget keys matching the SQL LIKE
	// pattern (e.g. "spendlimit:ws_1:%:2026-12").
	SpentSumTenths(ctx context.Context, pattern string) (int64, error)
}

// SpendRecorder lets the in-memory Store mirror task_budget charges so
// SpentSumTenths sees rolling charges without a DB query.
type SpendRecorder interface {
	RecordSpent(ctx context.Context, taskID string, tenths int64) error
}

// MemoryStore is the deterministic dev/test Store implementation.
type MemoryStore struct {
	mu       sync.Mutex
	policies map[string]Policy
	spent    map[string]int64 // task_budget equivalent, tenths of cents
	Budget   budget.TaskBudget
	Now      func() time.Time
}

func NewMemoryStore(b budget.TaskBudget) *MemoryStore {
	if b == nil {
		b = budget.NewInMemoryTaskBudget()
	}
	return &MemoryStore{policies: map[string]Policy{}, spent: map[string]int64{}, Budget: b}
}

func (s *MemoryStore) now() time.Time {
	if s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

func (s *MemoryStore) GetPolicy(_ context.Context, workspaceID string) (Policy, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.policies[workspaceID]
	if !ok {
		return Policy{WorkspaceID: workspaceID, Period: PeriodMonth, Overrides: map[string]Override{}}, nil
	}
	p.Overrides = cloneOverrides(p.Overrides)
	return p, nil
}

func (s *MemoryStore) PutPolicy(_ context.Context, p Policy, updatedBy string) (Policy, error) {
	p.Normalize()
	if err := p.Validate(); err != nil {
		return Policy{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	p.UpdatedBy = updatedBy
	p.UpdatedAt = s.now()
	s.policies[p.WorkspaceID] = p
	out := p
	out.Overrides = cloneOverrides(p.Overrides)
	return out, nil
}

func (s *MemoryStore) SpentTenths(_ context.Context, taskID string) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if v, ok := s.spent[taskID]; ok {
		return v, nil
	}
	return int64(s.Budget.Spent(taskID)), nil
}

func (s *MemoryStore) SpentSumTenths(_ context.Context, pattern string) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	parts := strings.Split(pattern, "%")
	var total int64
	for id, v := range s.spent {
		if likeMatch(id, parts) {
			total += v
		}
	}
	return total, nil
}

func likeMatch(s string, parts []string) bool {
	if len(parts) == 1 {
		return s == parts[0]
	}
	if !strings.HasPrefix(s, parts[0]) {
		return false
	}
	s = s[len(parts[0]):]
	for i := 1; i < len(parts); i++ {
		if i == len(parts)-1 {
			return strings.HasSuffix(s, parts[i])
		}
		idx := strings.Index(s, parts[i])
		if idx < 0 {
			return false
		}
		s = s[idx+len(parts[i]):]
	}
	return true
}

func (s *MemoryStore) RecordSpent(_ context.Context, taskID string, tenths int64) error {
	s.mu.Lock()
	s.spent[taskID] += tenths
	s.mu.Unlock()
	return nil
}

// AddSpent is a test helper that charges the underlying task_budget.
func (s *MemoryStore) AddSpent(taskID string, tenths int64) {
	_ = s.RecordSpent(context.Background(), taskID, tenths)
	s.Budget.SetLimit(taskID, 1<<30)
	_ = s.Budget.TryCharge(context.Background(), taskID, int(tenths))
}

func cloneOverrides(in map[string]Override) map[string]Override {
	out := make(map[string]Override, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

// PostgresStore reads/writes 0022.spend_pools + principal_spend_limits and
// reads rolling spend from 0012.task_budget.
type PostgresStore struct {
	pool *pgxpool.Pool
}

func NewPostgresStore(pool *pgxpool.Pool) *PostgresStore {
	return &PostgresStore{pool: pool}
}

// NewPostgresStoreFromEnv opens a PostgresStore from AEGIS_PG_DSN when set.
func NewPostgresStoreFromEnv() (Store, error) {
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
	return NewPostgresStore(pool), nil
}

func (s *PostgresStore) GetPolicy(ctx context.Context, workspaceID string) (Policy, error) {
	if s.pool == nil {
		return Policy{}, errors.New("spendlimit: nil pool")
	}
	p := Policy{WorkspaceID: workspaceID, Period: PeriodMonth, Overrides: map[string]Override{}}
	err := s.pool.QueryRow(ctx, `SELECT dept_id, shared_limit_usd, default_limit_usd, period,
		COALESCE(updated_by,''), COALESCE(updated_at, to_timestamp(0))
		FROM spend_pools WHERE workspace_id=$1`, workspaceID).Scan(
		&p.DeptID, &p.SharedLimitUSD, &p.DefaultLimitUSD, &p.Period, &p.UpdatedBy, &p.UpdatedAt)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return Policy{}, err
	}
	rows, err := s.pool.Query(ctx, `SELECT principal_id, mode, limit_usd
		FROM principal_spend_limits WHERE workspace_id=$1 ORDER BY principal_id`, workspaceID)
	if err != nil {
		return Policy{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, mode string
		var limit float64
		if err := rows.Scan(&id, &mode, &limit); err != nil {
			return Policy{}, err
		}
		p.Overrides[id] = Override{Mode: mode, LimitUSD: limit}
	}
	return p, rows.Err()
}

func (s *PostgresStore) PutPolicy(ctx context.Context, p Policy, updatedBy string) (Policy, error) {
	p.Normalize()
	if err := p.Validate(); err != nil {
		return Policy{}, err
	}
	if s.pool == nil {
		return Policy{}, errors.New("spendlimit: nil pool")
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Policy{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	_, err = tx.Exec(ctx, `
		INSERT INTO spend_pools (workspace_id, dept_id, shared_limit_usd, default_limit_usd, period, updated_by, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,now())
		ON CONFLICT (workspace_id) DO UPDATE SET
		  dept_id = EXCLUDED.dept_id, shared_limit_usd = EXCLUDED.shared_limit_usd,
		  default_limit_usd = EXCLUDED.default_limit_usd, period = EXCLUDED.period,
		  updated_by = EXCLUDED.updated_by, updated_at = now()`,
		p.WorkspaceID, p.DeptID, p.SharedLimitUSD, p.DefaultLimitUSD, p.Period, updatedBy)
	if err != nil {
		return Policy{}, err
	}
	ids := make([]string, 0, len(p.Overrides))
	for id := range p.Overrides {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	if len(ids) == 0 {
		if _, err = tx.Exec(ctx, `DELETE FROM principal_spend_limits WHERE workspace_id = $1`, p.WorkspaceID); err != nil {
			return Policy{}, err
		}
	} else {
		if _, err = tx.Exec(ctx, `DELETE FROM principal_spend_limits WHERE workspace_id = $1 AND NOT (principal_id = ANY($2))`, p.WorkspaceID, ids); err != nil {
			return Policy{}, err
		}
	}
	if len(ids) > 0 {
		b := &pgx.Batch{}
		for _, id := range ids {
			o := p.Overrides[id]
			b.Queue(`
				INSERT INTO principal_spend_limits (workspace_id, principal_id, mode, limit_usd, updated_by, updated_at)
				VALUES ($1,$2,$3,$4,$5,now())
				ON CONFLICT (workspace_id, principal_id) DO UPDATE SET
				  mode = EXCLUDED.mode, limit_usd = EXCLUDED.limit_usd,
				  updated_by = EXCLUDED.updated_by, updated_at = now()`,
				p.WorkspaceID, id, o.Mode, o.LimitUSD, updatedBy)
		}
		br := tx.SendBatch(ctx, b)
		for i := 0; i < b.Len(); i++ {
			if _, err = br.Exec(); err != nil {
				_ = br.Close()
				return Policy{}, err
			}
		}
		if err = br.Close(); err != nil {
			return Policy{}, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return Policy{}, err
	}
	p.UpdatedBy = updatedBy
	p.UpdatedAt = time.Now().UTC()
	return p, nil
}

func (s *PostgresStore) SpentTenths(ctx context.Context, taskID string) (int64, error) {
	if s.pool == nil {
		return 0, errors.New("spendlimit: nil pool")
	}
	var spent int64
	err := s.pool.QueryRow(ctx, `SELECT spent_cents FROM task_budget WHERE task_id=$1`, taskID).Scan(&spent)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil
	}
	return spent, err
}

func (s *PostgresStore) SpentSumTenths(ctx context.Context, pattern string) (int64, error) {
	if s.pool == nil {
		return 0, errors.New("spendlimit: nil pool")
	}
	var total int64
	err := s.pool.QueryRow(ctx, `SELECT COALESCE(SUM(spent_cents),0) FROM task_budget WHERE task_id LIKE $1`, pattern).Scan(&total)
	return total, err
}

var _ Store = (*MemoryStore)(nil)
var _ Store = (*PostgresStore)(nil)
