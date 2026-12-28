package audit

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/aegis/aegis/internal/pgpoolcfg"
	_ "github.com/jackc/pgx/v5/stdlib"
)

// PostgresLedger implements Ledger via PostgreSQL.
type PostgresLedger struct {
	db     *sql.DB
	ownsDB bool
}

// NewPostgresLedgerWithDB wraps an externally managed *sql.DB without taking ownership.
func NewPostgresLedgerWithDB(db *sql.DB) *PostgresLedger {
	return &PostgresLedger{db: db, ownsDB: false}
}

func NewPostgresLedger(ctx context.Context, dsn string) (*PostgresLedger, error) {
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		return nil, fmt.Errorf("open: %w", err)
	}
	pgpoolcfg.ConfigureSQLDB(db, int(pgpoolcfg.DefaultStoreMaxConns))
	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("ping: %w", err)
	}
	return &PostgresLedger{db: db, ownsDB: true}, nil
}

func (p *PostgresLedger) Append(ctx context.Context, ev Event) (int64, error) {
	chain, _ := json.Marshal(ev.AuthorityChain)

	// P1-C5: serialize appends via a transaction-scoped advisory lock +
	// include occurred_at explicitly so the bytes hashed match the bytes
	// stored. Without the lock, two concurrent appenders can read the
	// same prev_hash and insert two rows sharing it — a forked chain.
	// Without including occurred_at, the DB stored its own NOW() while
	// the Go side hashed timeNow(); verification by re-hashing the
	// row would produce a different hash (byte-inconsistent).
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback()

	// Acquire the audit-chain advisory lock. Postgres holds this for
	// the duration of the transaction; a concurrent appender blocks
	// here until our COMMIT/ROLLBACK.
	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(lock_key) FROM audit_chain_meta WHERE singleton = true`); err != nil {
		// Fallback: hardcode the same lock key as migration 0009.
		if _, err2 := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(4271977)`); err2 != nil {
			return 0, fmt.Errorf("advisory lock: %w", err2)
		}
	}

	// Read the previous row's hash. With the lock, no other appender
	// can interleave between this read and our INSERT below.
	var prev []byte
	err = tx.QueryRowContext(ctx,
		"SELECT COALESCE(row_hash, $1) FROM audit_ledger ORDER BY ledger_seq DESC LIMIT 1",
		GenesisHash,
	).Scan(&prev)
	if errors.Is(err, sql.ErrNoRows) {
		prev = GenesisHash
	} else if err != nil {
		return 0, fmt.Errorf("get prev hash: %w", err)
	}

	// Compute row hash BEFORE the INSERT (the hash is a function of
	// the canonical JSON, which is what the row will store).
	rowHash := HashChain(prev, ev)

	var id int64
	err = tx.QueryRowContext(ctx,
		`INSERT INTO audit_ledger (
            tenant_id, dept_id, workspace_id, task_id, run_id,
            principal_id, authority_chain, action, feature_flag,
            command, outcome, approval_id, occurred_at, prev_hash, row_hash, run_started_by
         ) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16)
         RETURNING ledger_seq`,
		ev.TenantID, nullable(ev.DeptID), ev.WorkspaceID, nullable(ev.TaskID), nullable(ev.RunID),
		ev.PrincipalID, chain, ev.Action, nullable(ev.FeatureFlag), nullable(ev.Command), ev.Outcome, nullable(ev.ApprovalID),
		ev.OccurredAt, prev, rowHash, nullable(ev.RunStartedBy),
	).Scan(&id)
	if err != nil {
		return 0, fmt.Errorf("insert: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("commit: %w", err)
	}
	return id, nil
}

// chainHashes computes the hash chain for a batch of events.
//
// It is pure: no database, no clock, no I/O. The invariant it encodes is
// the one the whole ledger rests on - row i's prev_hash is row i-1's
// row_hash, and row 0's prev_hash is the last committed hash - so it is
// kept separate from the SQL and unit-tested on its own.
//
// prevs[i] is the prev_hash stored for evs[i]; hashes[i] is its row_hash.
func chainHashes(prev []byte, evs []Event) (prevs, hashes [][]byte) {
	prevs = make([][]byte, len(evs))
	hashes = make([][]byte, len(evs))
	for i, ev := range evs {
		prevs[i] = prev
		hashes[i] = HashChain(prev, ev)
		prev = hashes[i]
	}
	return prevs, hashes
}

// AppendBatch appends a batch of events in ONE transaction: one advisory
// lock, one prev_hash read, one multi-row INSERT.
//
// Append stays the row-at-a-time path; this is the batch-capable
// counterpart that makes group commit possible (see batching.go). The
// chain stays intact because the advisory lock is held for the whole
// transaction and each row's prev_hash is the previous row's row_hash,
// computed in process as the batch is assembled (see chainHashes).
//
// The returned seqs are in the same order as evs.
func (p *PostgresLedger) AppendBatch(ctx context.Context, evs []Event) ([]int64, error) {
	if len(evs) == 0 {
		return nil, nil
	}
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback()

	// Same lock as Append: one cluster-wide advisory lock for the whole
	// transaction, so no other appender can interleave between the
	// prev_hash read and the INSERT.
	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(lock_key) FROM audit_chain_meta WHERE singleton = true`); err != nil {
		// Fallback: hardcode the same lock key as migration 0009.
		if _, err2 := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(4271977)`); err2 != nil {
			return nil, fmt.Errorf("advisory lock: %w", err2)
		}
	}

	// One prev_hash read for the whole batch.
	var prev []byte
	err = tx.QueryRowContext(ctx,
		"SELECT COALESCE(row_hash, $1) FROM audit_ledger ORDER BY ledger_seq DESC LIMIT 1",
		GenesisHash,
	).Scan(&prev)
	if errors.Is(err, sql.ErrNoRows) {
		prev = GenesisHash
	} else if err != nil {
		return nil, fmt.Errorf("get prev hash: %w", err)
	}

	prevs, hashes := chainHashes(prev, evs)

	const cols = 16
	var sb strings.Builder
	sb.WriteString(`INSERT INTO audit_ledger (
            tenant_id, dept_id, workspace_id, task_id, run_id,
            principal_id, authority_chain, action, feature_flag,
            command, outcome, approval_id, occurred_at, prev_hash, row_hash, run_started_by
         ) VALUES `)
	args := make([]any, 0, len(evs)*cols)
	for i, ev := range evs {
		chain, _ := json.Marshal(ev.AuthorityChain)
		if i > 0 {
			sb.WriteString(", ")
		}
		sb.WriteByte('(')
		for c := 0; c < cols; c++ {
			if c > 0 {
				sb.WriteByte(',')
			}
			sb.WriteByte('$')
			sb.WriteString(strconv.Itoa(i*cols + c + 1))
		}
		sb.WriteByte(')')
		args = append(args,
			ev.TenantID, nullable(ev.DeptID), ev.WorkspaceID, nullable(ev.TaskID), nullable(ev.RunID),
			ev.PrincipalID, chain, ev.Action, nullable(ev.FeatureFlag), nullable(ev.Command), ev.Outcome, nullable(ev.ApprovalID),
			ev.OccurredAt, prevs[i], hashes[i], nullable(ev.RunStartedBy))
	}
	sb.WriteString(" RETURNING ledger_seq")

	rows, err := tx.QueryContext(ctx, sb.String(), args...)
	if err != nil {
		return nil, fmt.Errorf("insert: %w", err)
	}
	var seqs []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, fmt.Errorf("scan ledger_seq: %w", err)
		}
		seqs = append(seqs, id)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, fmt.Errorf("insert: %w", err)
	}
	rows.Close()
	if len(seqs) != len(evs) {
		return nil, fmt.Errorf("insert: got %d ledger_seq for %d events", len(seqs), len(evs))
	}
	// ledger_seq is a BIGSERIAL, so the rows of one INSERT are numbered in
	// insertion order. Sorting the returned ids makes the event -> seq
	// mapping independent of the order RETURNING emits them in.
	sort.Slice(seqs, func(i, j int) bool { return seqs[i] < seqs[j] })

	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit: %w", err)
	}
	return seqs, nil
}

// ChainRow is a single row of the audit ledger returned by Replay.
// P1-C5: includes prev_hash + row_hash so the verify CLI (and tests)
// can recompute HashChain(prev, ev) and detect any drift.
type ChainRow struct {
	Seq      int64
	Event    Event
	PrevHash []byte
	RowHash  []byte
}

// VerifyChain walks the chain returned by ReplayChain and reports the
// first broken row, if any. Pure function — no I/O. Returns the
// index of the first failing row (0-based) and the expected vs
// computed hashes, or -1 if the chain is intact.
//
// When rows starts at a mid-chain sequence (rows[0].Seq > 1, e.g. via
// `aegis-cli audit verify --from-seq N`), prev is seeded from rows[0].PrevHash
// so continuity and hash integrity are verified across the requested slice.
func VerifyChain(rows []ChainRow) (brokenAt int, prevHashExpected, prevHashGot []byte) {
	if len(rows) == 0 {
		return -1, nil, nil
	}
	prev := GenesisHash
	if rows[0].Seq > 1 && len(rows[0].PrevHash) == 32 {
		prev = rows[0].PrevHash
	}
	for i, r := range rows {
		if !bytes.Equal(r.PrevHash, prev) {
			return i, prev, r.PrevHash
		}
		computed := HashChain(prev, r.Event)
		if !bytes.Equal(computed, r.RowHash) && !matchesLegacyHash(prev, r.Event, r.RowHash) {
			return i, computed, r.RowHash
		}
		prev = r.RowHash
	}
	return -1, nil, nil
}

func (p *PostgresLedger) Replay(ctx context.Context, afterSeq int64, limit int) ([]Event, error) {
	if limit <= 0 {
		limit = 100
	}
	rows, err := p.db.QueryContext(ctx,
		`SELECT ledger_seq, occurred_at, tenant_id, COALESCE(dept_id,''), workspace_id, COALESCE(task_id,''), COALESCE(run_id,''),
                principal_id, authority_chain, action, COALESCE(feature_flag,''), COALESCE(command,''), outcome, COALESCE(approval_id,''), COALESCE(run_started_by,'')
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
		if err := rows.Scan(&seq, &ev.OccurredAt, &ev.TenantID, &ev.DeptID, &ev.WorkspaceID, &ev.TaskID, &ev.RunID, &ev.PrincipalID, &chainJSON, &ev.Action, &ev.FeatureFlag, &ev.Command, &ev.Outcome, &ev.ApprovalID, &ev.RunStartedBy); err != nil {
			return nil, err
		}
		_ = json.Unmarshal(chainJSON, &ev.AuthorityChain)
		out = append(out, ev)
	}
	return out, rows.Err()
}

// ReplayChain is the chain-aware counterpart to Replay. Returns the
// prev/row hashes for each row so the verify CLI/tests can validate.
func (p *PostgresLedger) ReplayChain(ctx context.Context, afterSeq int64, limit int) ([]ChainRow, error) {
	if limit <= 0 {
		limit = 100
	}
	rows, err := p.db.QueryContext(ctx,
		`SELECT ledger_seq, occurred_at, tenant_id, COALESCE(dept_id,''), workspace_id, COALESCE(task_id,''), COALESCE(run_id,''),
                principal_id, authority_chain, action, COALESCE(feature_flag,''), COALESCE(command,''), outcome, COALESCE(approval_id,''), COALESCE(run_started_by,''),
                prev_hash, row_hash
         FROM audit_ledger WHERE ledger_seq > $1 ORDER BY ledger_seq ASC LIMIT $2`, afterSeq, limit)
	if err != nil {
		return nil, fmt.Errorf("query: %w", err)
	}
	defer rows.Close()
	var out []ChainRow
	for rows.Next() {
		var row ChainRow
		var chainJSON []byte
		if err := rows.Scan(
			&row.Seq, &row.Event.OccurredAt,
			&row.Event.TenantID, &row.Event.DeptID, &row.Event.WorkspaceID,
			&row.Event.TaskID, &row.Event.RunID, &row.Event.PrincipalID,
			&chainJSON, &row.Event.Action, &row.Event.FeatureFlag, &row.Event.Command,
			&row.Event.Outcome, &row.Event.ApprovalID, &row.Event.RunStartedBy,
			&row.PrevHash, &row.RowHash,
		); err != nil {
			return nil, err
		}
		_ = json.Unmarshal(chainJSON, &row.Event.AuthorityChain)
		out = append(out, row)
	}
	return out, rows.Err()
}

func (p *PostgresLedger) Close() error {
	if !p.ownsDB || p.db == nil {
		return nil
	}
	return p.db.Close()
}

func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}

var _ Ledger = (*PostgresLedger)(nil)
var _ BatchAppender = (*PostgresLedger)(nil)
