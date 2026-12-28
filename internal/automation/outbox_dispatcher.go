package automation

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/aegis/aegis/internal/queue"
	"github.com/aegis/aegis/internal/pgpoolcfg"
	_ "github.com/jackc/pgx/v5/stdlib"
)

// OutboxEvent represents one row from ws_change_outbox (migration 0023).
type OutboxEvent struct {
	ID           int64
	WorkspaceID  string
	TableID      string
	TableSlug    string
	RecordID     string
	Op           string // insert | update | delete
	NewData      json.RawMessage
	SkipAIFields bool
	CreatedAt    time.Time
}

// OutboxStore claims and acknowledges ws_change_outbox rows safely across instances.
type OutboxStore interface {
	ClaimPending(ctx context.Context, limit int) ([]OutboxEvent, error)
	MarkProcessed(ctx context.Context, ids []int64) error
}

// TransactionalOutboxStore keeps FOR UPDATE SKIP LOCKED row locks held until
// the handler completes and processed_at is updated inside the same transaction.
type TransactionalOutboxStore interface {
	ProcessPendingTx(ctx context.Context, limit int, fn func(ctx context.Context, events []OutboxEvent) ([]int64, error)) error
}

// PostgresOutboxStore backs OutboxStore using FOR UPDATE SKIP LOCKED (no local mutex state).
type PostgresOutboxStore struct {
	db     *sql.DB
	ownsDB bool
}

// NewPostgresOutboxStoreWithDB wraps an externally managed *sql.DB without taking ownership.
func NewPostgresOutboxStoreWithDB(db *sql.DB) *PostgresOutboxStore {
	return &PostgresOutboxStore{db: db, ownsDB: false}
}

func NewPostgresOutboxStore(ctx context.Context, dsn string) (*PostgresOutboxStore, error) {
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		return nil, fmt.Errorf("automation/outbox: open: %w", err)
	}
	pgpoolcfg.ConfigureSQLDB(db, int(pgpoolcfg.DefaultStoreMaxConns))
	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("automation/outbox: ping: %w", err)
	}
	return &PostgresOutboxStore{db: db, ownsDB: true}, nil
}

func (s *PostgresOutboxStore) Close() error {
	if !s.ownsDB || s.db == nil {
		return nil
	}
	return s.db.Close()
}

func (s *PostgresOutboxStore) ClaimPending(ctx context.Context, limit int) ([]OutboxEvent, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, workspace_id, table_id, table_slug, record_id, op, new_data, skip_ai_fields, created_at
		  FROM ws_change_outbox
		 WHERE processed_at IS NULL
		 ORDER BY id ASC
		 LIMIT $1
		 FOR UPDATE SKIP LOCKED`, limit)
	if err != nil {
		return nil, fmt.Errorf("automation/outbox: claim: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []OutboxEvent
	for rows.Next() {
		var ev OutboxEvent
		var newData []byte
		if err := rows.Scan(&ev.ID, &ev.WorkspaceID, &ev.TableID, &ev.TableSlug, &ev.RecordID, &ev.Op, &newData, &ev.SkipAIFields, &ev.CreatedAt); err != nil {
			return nil, err
		}
		ev.NewData = append(json.RawMessage(nil), newData...)
		out = append(out, ev)
	}
	return out, rows.Err()
}

func (s *PostgresOutboxStore) MarkProcessed(ctx context.Context, ids []int64) error {
	if len(ids) == 0 {
		return nil
	}
	_, err := s.db.ExecContext(ctx, `UPDATE ws_change_outbox SET processed_at = NOW() WHERE id = ANY($1)`, ids)
	return err
}

// ProcessPendingTx runs SELECT ... FOR UPDATE SKIP LOCKED, invokes fn, and marks
// returned IDs processed inside a single transaction so multi-instance gateways
// never double-claim the same ws_change_outbox row.
func (s *PostgresOutboxStore) ProcessPendingTx(ctx context.Context, limit int, fn func(ctx context.Context, events []OutboxEvent) ([]int64, error)) error {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("automation/outbox: begin tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	rows, err := tx.QueryContext(ctx, `
		SELECT id, workspace_id, table_id, table_slug, record_id, op, new_data, skip_ai_fields, created_at
		  FROM ws_change_outbox
		 WHERE processed_at IS NULL
		 ORDER BY id ASC
		 LIMIT $1
		 FOR UPDATE SKIP LOCKED`, limit)
	if err != nil {
		return fmt.Errorf("automation/outbox: claim tx: %w", err)
	}
	var events []OutboxEvent
	for rows.Next() {
		var ev OutboxEvent
		var newData []byte
		if err := rows.Scan(&ev.ID, &ev.WorkspaceID, &ev.TableID, &ev.TableSlug, &ev.RecordID, &ev.Op, &newData, &ev.SkipAIFields, &ev.CreatedAt); err != nil {
			_ = rows.Close()
			return err
		}
		ev.NewData = append(json.RawMessage(nil), newData...)
		events = append(events, ev)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	_ = rows.Close()
	if len(events) == 0 {
		return tx.Commit()
	}
	processedIDs, err := fn(ctx, events)
	if err != nil {
		return err
	}
	if len(processedIDs) > 0 {
		if _, err := tx.ExecContext(ctx, `UPDATE ws_change_outbox SET processed_at = NOW() WHERE id = ANY($1)`, processedIDs); err != nil {
			return fmt.Errorf("automation/outbox: mark tx: %w", err)
		}
	}
	return tx.Commit()
}

// MatchesDBChange reports whether an enabled db_change automation should fire for ev.
// Prevents AI autofill feedback loops when ev.SkipAIFields is true.
func MatchesDBChange(a Automation, ev OutboxEvent) bool {
	if !a.Enabled || a.Trigger.Kind != TriggerDBChange {
		return false
	}
	if a.WorkspaceID != ev.WorkspaceID {
		return false
	}
	if strings.TrimSpace(a.Trigger.TableSlug) == "" || a.Trigger.TableSlug != ev.TableSlug {
		return false
	}
	if ev.SkipAIFields && strings.EqualFold(a.Template.Engine, "ai_autofill") {
		return false
	}
	if len(a.Trigger.Ops) == 0 {
		return true
	}
	for _, op := range a.Trigger.Ops {
		if strings.EqualFold(strings.TrimSpace(op), ev.Op) {
			return true
		}
	}
	return false
}

// OutboxDispatcher drains ws_change_outbox events through the single queue.Enqueuer choke point.
type OutboxDispatcher struct {
	Outbox  OutboxStore
	Store   AutomationStore
	Enq     queue.Enqueuer
	Locker  OccurrenceLocker
	NewID   func() string
}

// Tick processes up to 100 pending outbox rows and returns the count of dispatches enqueued.
func (d *OutboxDispatcher) Tick(ctx context.Context, _ time.Time) (int, error) {
	if d == nil || d.Outbox == nil || d.Store == nil || d.Enq == nil {
		return 0, nil
	}
	dispatched := 0
	process := func(pctx context.Context, events []OutboxEvent) ([]int64, error) {
		autos, err := d.Store.List(pctx)
		if err != nil {
			return nil, err
		}
		processedIDs := make([]int64, 0, len(events))
		for _, ev := range events {
			for _, a := range autos {
				if !MatchesDBChange(a, ev) {
					continue
				}
				occKey := fmt.Sprintf("dbchg:%d:%s", ev.ID, a.ID)
				if d.Locker != nil {
					claimed, lerr := d.Locker.Acquire(pctx, occKey, 24*time.Hour)
					if lerr != nil || !claimed {
						continue
					}
				}
				runID := fmt.Sprintf("run_dbc_%d_%s", ev.ID, a.ID)
				if d.NewID != nil {
					runID = d.NewID()
				}
				prompt := fmt.Sprintf("%s\n\n[db_change] table=%s op=%s record_id=%s", a.Template.Prompt, ev.TableSlug, ev.Op, ev.RecordID)
				if len(ev.NewData) > 0 {
					prompt += " data=" + string(ev.NewData)
				}
				_, err := d.Enq.Enqueue(pctx, queue.DispatchTask{
					RunID:       runID,
					TaskID:      "auto:" + a.ID,
					WorkspaceID: a.WorkspaceID,
					PrincipalID: a.Template.PrincipalID,
					TenantID:    a.Template.TenantID,
					Prompt:      prompt,
					Lane:        a.Template.Lane,
					Engine:      a.Template.Engine,
				})
				if err == nil {
					dispatched++
				}
			}
			processedIDs = append(processedIDs, ev.ID)
		}
		return processedIDs, nil
	}
	if txStore, ok := d.Outbox.(TransactionalOutboxStore); ok {
		err := txStore.ProcessPendingTx(ctx, 100, process)
		return dispatched, err
	}
	events, err := d.Outbox.ClaimPending(ctx, 100)
	if err != nil || len(events) == 0 {
		return 0, err
	}
	processedIDs, err := process(ctx, events)
	if err != nil {
		return dispatched, err
	}
	if err := d.Outbox.MarkProcessed(ctx, processedIDs); err != nil {
		return dispatched, err
	}
	return dispatched, nil
}
