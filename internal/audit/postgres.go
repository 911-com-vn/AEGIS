package audit

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	_ "github.com/jackc/pgx/v5/stdlib"
)

// PostgresLedger implements Ledger via PostgreSQL.
type PostgresLedger struct {
	db *sql.DB
}

func NewPostgresLedger(ctx context.Context, dsn string) (*PostgresLedger, error) {
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		return nil, fmt.Errorf("open: %w", err)
	}
	if err := db.PingContext(ctx); err != nil {
		return nil, fmt.Errorf("ping: %w", err)
	}
	return &PostgresLedger{db: db}, nil
}

func (p *PostgresLedger) Append(ctx context.Context, ev Event) (int64, error) {
	chain, _ := json.Marshal(ev.AuthorityChain)
	var prev []byte
	// Get the previous row's hash. Empty table => prev = GenesisHash.
	err := p.db.QueryRowContext(ctx, "SELECT COALESCE(row_hash, $1) FROM audit_ledger ORDER BY ledger_seq DESC LIMIT 1", GenesisHash).Scan(&prev)
	if errors.Is(err, sql.ErrNoRows) {
		prev = GenesisHash
	} else if err != nil {
		return 0, fmt.Errorf("get prev hash: %w", err)
	}
	rowHash := HashChain(prev, ev)

	var id int64
	err = p.db.QueryRowContext(ctx,
		`INSERT INTO audit_ledger (tenant_id, dept_id, workspace_id, task_id, run_id, principal_id, authority_chain, action, feature_flag, command, outcome, approval_id, prev_hash, row_hash)
         VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14)
         RETURNING ledger_seq`,
		ev.TenantID, nullable(ev.DeptID), ev.WorkspaceID, nullable(ev.TaskID), nullable(ev.RunID),
		ev.PrincipalID, chain, ev.Action, nullable(ev.FeatureFlag), nullable(ev.Command), ev.Outcome, nullable(ev.ApprovalID), prev, rowHash,
	).Scan(&id)
	if err != nil {
		return 0, fmt.Errorf("insert: %w", err)
	}
	return id, nil
}

func (p *PostgresLedger) Replay(ctx context.Context, afterSeq int64, limit int) ([]Event, error) {
	if limit <= 0 {
		limit = 100
	}
	rows, err := p.db.QueryContext(ctx,
		`SELECT ledger_seq, occurred_at, tenant_id, COALESCE(dept_id,''), workspace_id, COALESCE(task_id,''), COALESCE(run_id,''),
                principal_id, authority_chain, action, COALESCE(feature_flag,''), COALESCE(command,''), outcome, COALESCE(approval_id,'')
         FROM audit_ledger WHERE ledger_seq > $1 ORDER BY ledger_seq ASC LIMIT $2`, afterSeq, limit)
	if err != nil {
		return nil, fmt.Errorf("query: %w", err)
	}
	defer rows.Close()
	var out []Event
	for rows.Next() {
		var ev Event
		var chainJSON []byte
		var seq int64
		if err := rows.Scan(&seq, &ev.OccurredAt, &ev.TenantID, &ev.DeptID, &ev.WorkspaceID, &ev.TaskID, &ev.RunID, &ev.PrincipalID, &chainJSON, &ev.Action, &ev.FeatureFlag, &ev.Command, &ev.Outcome, &ev.ApprovalID); err != nil {
			return nil, err
		}
		_ = json.Unmarshal(chainJSON, &ev.AuthorityChain)
		out = append(out, ev)
	}
	return out, rows.Err()
}

func (p *PostgresLedger) Close() error { return p.db.Close() }

func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}

var _ Ledger = (*PostgresLedger)(nil)
