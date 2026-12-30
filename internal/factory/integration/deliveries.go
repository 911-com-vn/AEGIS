package integration

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Delivery states from migration 0020.
const (
	StatusAccepted   = "accepted"
	StatusMatched    = "matched"
	StatusDispatched = "dispatched"
	StatusDone       = "done"
	StatusIgnored    = "ignored"
	StatusFailed     = "failed"
	StatusRejected   = "rejected"
)

var ErrDeliveryNotFound = errors.New("delivery_not_found")

// Delivery mirrors one row of integration_deliveries (§4).
type Delivery struct {
	ID                   string          `json:"id"`
	Source               string          `json:"source"`
	DeliveryID           string          `json:"delivery_id"`
	WorkspaceID          string          `json:"workspace_id,omitempty"`
	FactoryID            string          `json:"factory_id,omitempty"`
	EventKind            string          `json:"event_kind,omitempty"`
	Action               string          `json:"action,omitempty"`
	SignatureOK          bool            `json:"signature_ok"`
	ReceivedAt           time.Time       `json:"received_at"`
	PayloadSHA256        string          `json:"payload_sha256"`
	Payload              json.RawMessage `json:"payload,omitempty"`
	ProcessStatus        string          `json:"process_status"`
	Processed            bool            `json:"processed"`
	ProcessedAt          *time.Time      `json:"processed_at,omitempty"`
	Attempts             int             `json:"attempts"`
	Error                string          `json:"error,omitempty"`
	MatchedAutomationIDs []string        `json:"matched_automation_ids"`
	WorkItemID           string          `json:"work_item_id,omitempty"`
	WorkItemIDs          []string        `json:"work_item_ids"`
	SkipReason           string          `json:"skip_reason,omitempty"`
	IsTest               bool            `json:"is_test"`
}

// DeliveryPatch is the terminal/processing update applied by the worker.
type DeliveryPatch struct {
	WorkspaceID          *string
	FactoryID            *string
	EventKind            *string
	Action               *string
	ProcessStatus        *string
	Processed            *bool
	Error                *string
	Attempts             *int
	MatchedAutomationIDs []string
	WorkItemIDs          []string
	SkipReason           *string
	IsTest               *bool
}

// DeliveryStore is the ledger persistence surface (spec §3).
type DeliveryStore interface {
	// InsertIdempotent inserts a delivery keyed by (source, delivery_id).
	// The bool return is true for a fresh insert, false for a duplicate.
	InsertIdempotent(ctx context.Context, d Delivery) (Delivery, bool, error)
	Get(ctx context.Context, id string) (Delivery, error)
	GetByExternalID(ctx context.Context, source, deliveryID string) (Delivery, error)
	Update(ctx context.Context, id string, p DeliveryPatch) (Delivery, error)
	List(ctx context.Context, factoryID, source, status string, since time.Time, limit int) ([]Delivery, error)
	Retention(ctx context.Context, olderThan time.Time, keepRejectedDays int) (int64, error)
}

// LastDeliveryLookup is the optional seam used by use_last_delivery (D19.11).
type LastDeliveryLookup interface {
	LastDelivery(ctx context.Context, factoryID, source string, includeTest bool) (Delivery, error)
}

// MemoryDeliveryStore is the deterministic test/dev implementation with the
// same unique constraint semantics as 0020.
type MemoryDeliveryStore struct {
	mu    sync.Mutex
	byID  map[string]Delivery
	order []string
	now   func() time.Time
}

func NewMemoryDeliveryStore() *MemoryDeliveryStore {
	return &MemoryDeliveryStore{byID: map[string]Delivery{}, now: time.Now}
}

func (s *MemoryDeliveryStore) InsertIdempotent(_ context.Context, d Delivery) (Delivery, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := d.Source + "\x00" + d.DeliveryID
	for _, id := range s.order {
		old := s.byID[id]
		if old.Source+"\x00"+old.DeliveryID == key {
			return old, false, nil
		}
	}
	if d.ID == "" {
		d.ID = "dlv_" + fmt.Sprintf("%d", len(s.order)+1)
	}
	if d.ProcessStatus == "" {
		d.ProcessStatus = StatusAccepted
	}
	if d.ReceivedAt.IsZero() {
		if s.now != nil {
			d.ReceivedAt = s.now().UTC()
		} else {
			d.ReceivedAt = time.Now().UTC()
		}
	}
	if d.MatchedAutomationIDs == nil {
		d.MatchedAutomationIDs = []string{}
	}
	if d.WorkItemIDs == nil {
		d.WorkItemIDs = []string{}
	}
	s.byID[d.ID] = d
	s.order = append(s.order, d.ID)
	return d, true, nil
}

func (s *MemoryDeliveryStore) Get(_ context.Context, id string) (Delivery, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d, ok := s.byID[id]
	if !ok {
		return Delivery{}, ErrDeliveryNotFound
	}
	return d, nil
}

func (s *MemoryDeliveryStore) GetByExternalID(_ context.Context, source, deliveryID string) (Delivery, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, id := range s.order {
		d := s.byID[id]
		if d.Source == source && d.DeliveryID == deliveryID {
			return d, nil
		}
	}
	return Delivery{}, ErrDeliveryNotFound
}

func (s *MemoryDeliveryStore) Update(_ context.Context, id string, p DeliveryPatch) (Delivery, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d, ok := s.byID[id]
	if !ok {
		return Delivery{}, ErrDeliveryNotFound
	}
	if p.WorkspaceID != nil {
		d.WorkspaceID = *p.WorkspaceID
	}
	if p.FactoryID != nil {
		d.FactoryID = *p.FactoryID
	}
	if p.EventKind != nil {
		d.EventKind = *p.EventKind
	}
	if p.Action != nil {
		d.Action = *p.Action
	}
	if p.ProcessStatus != nil {
		d.ProcessStatus = *p.ProcessStatus
	}
	if p.Processed != nil {
		d.Processed = *p.Processed
		if *p.Processed && d.ProcessedAt == nil {
			t := time.Now().UTC()
			d.ProcessedAt = &t
		}
	}
	if p.Error != nil {
		d.Error = *p.Error
	}
	if p.Attempts != nil {
		d.Attempts = *p.Attempts
	}
	if p.MatchedAutomationIDs != nil {
		d.MatchedAutomationIDs = append([]string(nil), p.MatchedAutomationIDs...)
	}
	if p.WorkItemIDs != nil {
		d.WorkItemIDs = append([]string(nil), p.WorkItemIDs...)
		if len(d.WorkItemIDs) > 0 {
			d.WorkItemID = d.WorkItemIDs[0]
		}
	}
	if p.SkipReason != nil {
		d.SkipReason = *p.SkipReason
	}
	if p.IsTest != nil {
		d.IsTest = *p.IsTest
	}
	s.byID[id] = d
	return d, nil
}

func (s *MemoryDeliveryStore) List(_ context.Context, factoryID, source, status string, since time.Time, limit int) ([]Delivery, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []Delivery{}
	for i := len(s.order) - 1; i >= 0; i-- {
		d := s.byID[s.order[i]]
		if factoryID != "" && d.FactoryID != factoryID {
			continue
		}
		if source != "" && d.Source != source {
			continue
		}
		if status != "" && d.ProcessStatus != status {
			continue
		}
		if !since.IsZero() && d.ReceivedAt.Before(since) {
			continue
		}
		out = append(out, d)
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out, nil
}

func (s *MemoryDeliveryStore) Retention(_ context.Context, olderThan time.Time, keepRejectedDays int) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var n int64
	for _, id := range s.order {
		d := s.byID[id]
		if !d.ReceivedAt.Before(olderThan) {
			continue
		}
		if !d.SignatureOK && d.ReceivedAt.After(time.Now().Add(-time.Duration(keepRejectedDays)*24*time.Hour)) {
			continue
		}
		delete(s.byID, id)
		n++
	}
	kept := s.order[:0]
	for _, id := range s.order {
		if _, ok := s.byID[id]; ok {
			kept = append(kept, id)
		}
	}
	s.order = kept
	return n, nil
}

// LastDelivery returns the most recent non-manual delivery for a factory and
// source, optionally restricted to production (includeTest=false).
func (s *MemoryDeliveryStore) LastDelivery(_ context.Context, factoryID, source string, includeTest bool) (Delivery, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := len(s.order) - 1; i >= 0; i-- {
		d := s.byID[s.order[i]]
		if factoryID != "" && d.FactoryID != factoryID {
			continue
		}
		if source != "" && d.Source != source {
			continue
		}
		if !includeTest && d.IsTest {
			continue
		}
		if d.Source == "manual" {
			continue
		}
		return d, nil
	}
	return Delivery{}, ErrDeliveryNotFound
}

// Snapshot returns all deliveries ordered by insertion (test helper).
func (s *MemoryDeliveryStore) Snapshot() []Delivery {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Delivery, 0, len(s.order))
	for _, id := range s.order {
		out = append(out, s.byID[id])
	}
	return out
}

// ---- PostgreSQL implementation (0020) ------------------------------------

// DBTX is the subset of pgx.Conn / pgx.Tx / pgxpool used by F19 stores.
type DBTX interface {
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
	Query(context.Context, string, ...any) (pgx.Rows, error)
	QueryRow(context.Context, string, ...any) pgx.Row
}

// PostgresDeliveryStore persists deliveries in integration_deliveries (0020).
type PostgresDeliveryStore struct {
	pool *pgxpool.Pool
}

func NewPostgresDeliveryStore(pool *pgxpool.Pool) *PostgresDeliveryStore {
	return &PostgresDeliveryStore{pool: pool}
}

func (s *PostgresDeliveryStore) db() DBTX { return s.pool }

// InsertIdempotentAttributed inserts a delivery inside an attributed tx (D19.10).
func (s *PostgresDeliveryStore) InsertIdempotentAttributed(ctx context.Context, a *Admission, source, id, authorityChain string, d Delivery) (Delivery, bool, error) {
	tx, err := BeginAttributedTx(ctx, s.pool, a, source, id, authorityChain)
	if err != nil {
		return Delivery{}, false, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	created, fresh, err := s.insertOn(ctx, tx, d)
	if err != nil {
		return Delivery{}, false, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Delivery{}, false, err
	}
	return created, fresh, nil
}

func (s *PostgresDeliveryStore) InsertIdempotent(ctx context.Context, d Delivery) (Delivery, bool, error) {
	return s.insertOn(ctx, s.db(), d)
}

func (s *PostgresDeliveryStore) insertOn(ctx context.Context, db DBTX, d Delivery) (Delivery, bool, error) {
	if d.ProcessStatus == "" {
		d.ProcessStatus = StatusAccepted
	}
	var payload any
	if len(d.Payload) > 0 {
		payload = []byte(d.Payload)
	}
	tag, err := db.Exec(ctx, `
		INSERT INTO integration_deliveries
		  (id, source, delivery_id, workspace_id, factory_id, event_kind, action,
		   signature_ok, received_at, payload_sha256, payload, process_status, attempts,
		   matched_automation_ids, work_item_ids, skip_reason, is_test)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,COALESCE($9, NOW()),$10,$11,$12,$13,$14,$15,$16,$17)
		ON CONFLICT (source, delivery_id) DO NOTHING`,
		d.ID, d.Source, d.DeliveryID, nullable(d.WorkspaceID), nullable(d.FactoryID),
		d.EventKind, d.Action, d.SignatureOK, nullableTime(d.ReceivedAt), d.PayloadSHA256,
		payload, d.ProcessStatus, d.Attempts, jsonArray(d.MatchedAutomationIDs), jsonArray(d.WorkItemIDs),
		nullable(d.SkipReason), d.IsTest)
	if err != nil {
		return Delivery{}, false, fmt.Errorf("integration/deliveries insert: %w", err)
	}
	if tag.RowsAffected() == 0 {
		existing, err := scanDelivery(db.QueryRow(ctx, "SELECT "+deliveryColumns+" FROM integration_deliveries WHERE source=$1 AND delivery_id=$2", d.Source, d.DeliveryID))
		return existing, false, err
	}
	created, err := scanDelivery(db.QueryRow(ctx, "SELECT "+deliveryColumns+" FROM integration_deliveries WHERE id=$1", d.ID))
	return created, err == nil, err
}

const deliveryColumns = `id, source, delivery_id, workspace_id, factory_id, event_kind, action,
	signature_ok, received_at, payload_sha256, payload, process_status, processed,
	processed_at, attempts, error, matched_automation_ids, work_item_id, work_item_ids,
	COALESCE(skip_reason,''), is_test`

func scanDelivery(row pgx.Row) (Delivery, error) {
	var d Delivery
	var ws, fac, errText, wiID *string
	var payload []byte
	var matched, wis []byte
	var processedAt *time.Time
	if err := row.Scan(&d.ID, &d.Source, &d.DeliveryID, &ws, &fac, &d.EventKind, &d.Action,
		&d.SignatureOK, &d.ReceivedAt, &d.PayloadSHA256, &payload, &d.ProcessStatus, &d.Processed,
		&processedAt, &d.Attempts, &errText, &matched, &wiID, &wis, &d.SkipReason, &d.IsTest); err != nil {
		return d, err
	}
	d.WorkspaceID, d.FactoryID, d.Error, d.WorkItemID = deref(ws), deref(fac), deref(errText), deref(wiID)
	d.ProcessedAt = processedAt
	d.Payload = json.RawMessage(payload)
	_ = json.Unmarshal(matched, &d.MatchedAutomationIDs)
	_ = json.Unmarshal(wis, &d.WorkItemIDs)
	if d.MatchedAutomationIDs == nil {
		d.MatchedAutomationIDs = []string{}
	}
	if d.WorkItemIDs == nil {
		d.WorkItemIDs = []string{}
	}
	return d, nil
}

func (s *PostgresDeliveryStore) Get(ctx context.Context, id string) (Delivery, error) {
	d, err := scanDelivery(s.db().QueryRow(ctx, "SELECT "+deliveryColumns+" FROM integration_deliveries WHERE id=$1", id))
	if errors.Is(err, pgx.ErrNoRows) {
		return Delivery{}, ErrDeliveryNotFound
	}
	return d, err
}

func (s *PostgresDeliveryStore) GetByExternalID(ctx context.Context, source, deliveryID string) (Delivery, error) {
	d, err := scanDelivery(s.db().QueryRow(ctx, "SELECT "+deliveryColumns+" FROM integration_deliveries WHERE source=$1 AND delivery_id=$2", source, deliveryID))
	if errors.Is(err, pgx.ErrNoRows) {
		return Delivery{}, ErrDeliveryNotFound
	}
	return d, err
}

// UpdateAttributed performs the delivery update inside a transaction with
// D19.10 SET LOCAL attribution statements.
func (s *PostgresDeliveryStore) UpdateAttributed(ctx context.Context, a *Admission, source, id, authorityChain string, p DeliveryPatch) (Delivery, error) {
	tx, err := BeginAttributedTx(ctx, s.pool, a, source, id, authorityChain)
	if err != nil {
		return Delivery{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	d, err := s.updateOn(ctx, tx, id, p)
	if err != nil {
		return Delivery{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Delivery{}, err
	}
	return d, nil
}

func (s *PostgresDeliveryStore) Update(ctx context.Context, id string, p DeliveryPatch) (Delivery, error) {
	return s.updateOn(ctx, s.db(), id, p)
}

func (s *PostgresDeliveryStore) updateOn(ctx context.Context, db DBTX, id string, p DeliveryPatch) (Delivery, error) {
	sets := []string{}
	args := []any{id}
	add := func(col string, val any) {
		args = append(args, val)
		sets = append(sets, fmt.Sprintf("%s = $%d", col, len(args)))
	}
	if p.WorkspaceID != nil {
		add("workspace_id", nullable(*p.WorkspaceID))
	}
	if p.FactoryID != nil {
		add("factory_id", nullable(*p.FactoryID))
	}
	if p.EventKind != nil {
		add("event_kind", *p.EventKind)
	}
	if p.Action != nil {
		add("action", *p.Action)
	}
	if p.ProcessStatus != nil {
		add("process_status", *p.ProcessStatus)
	}
	if p.Processed != nil {
		add("processed", *p.Processed)
		if *p.Processed {
			sets = append(sets, "processed_at = COALESCE(processed_at, NOW())")
		}
	}
	if p.Error != nil {
		add("error", nullable(*p.Error))
	}
	if p.Attempts != nil {
		add("attempts", *p.Attempts)
	}
	if p.MatchedAutomationIDs != nil {
		add("matched_automation_ids", jsonArray(p.MatchedAutomationIDs))
	}
	if p.WorkItemIDs != nil {
		add("work_item_ids", jsonArray(p.WorkItemIDs))
		if len(p.WorkItemIDs) > 0 {
			args = append(args, p.WorkItemIDs[0])
			sets = append(sets, fmt.Sprintf("work_item_id = $%d", len(args)))
		}
	}
	if p.SkipReason != nil {
		add("skip_reason", nullable(*p.SkipReason))
	}
	if p.IsTest != nil {
		add("is_test", *p.IsTest)
	}
	if len(sets) == 0 {
		return s.Get(ctx, id)
	}
	query := "UPDATE integration_deliveries SET " + joinSets(sets) + " WHERE id=$1 RETURNING " + deliveryColumns
	d, err := scanDelivery(db.QueryRow(ctx, query, args...))
	if errors.Is(err, pgx.ErrNoRows) {
		return Delivery{}, ErrDeliveryNotFound
	}
	return d, err
}

func (s *PostgresDeliveryStore) List(ctx context.Context, factoryID, source, status string, since time.Time, limit int) ([]Delivery, error) {
	sets := []string{}
	args := []any{}
	if factoryID != "" {
		args = append(args, factoryID)
		sets = append(sets, fmt.Sprintf("factory_id = $%d", len(args)))
	}
	if source != "" {
		args = append(args, source)
		sets = append(sets, fmt.Sprintf("source = $%d", len(args)))
	}
	if status != "" {
		args = append(args, status)
		sets = append(sets, fmt.Sprintf("process_status = $%d", len(args)))
	}
	if !since.IsZero() {
		args = append(args, since)
		sets = append(sets, fmt.Sprintf("received_at >= $%d", len(args)))
	}
	q := "SELECT " + deliveryColumns + " FROM integration_deliveries"
	if len(sets) > 0 {
		q += " WHERE " + joinSets(sets)
	}
	q += " ORDER BY received_at DESC"
	if limit > 0 {
		args = append(args, limit)
		q += fmt.Sprintf(" LIMIT $%d", len(args))
	}
	rows, err := s.db().Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Delivery{}
	for rows.Next() {
		d, err := scanDelivery(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// buildLastDeliveryQuery builds explicit SQL predicates so PostgreSQL 18+
// prepared statements preserve composite index scans instead of degrading to
// generic-plan scans on execution #6+.
func buildLastDeliveryQuery(factoryID, source string, includeTest bool) (string, []any) {
	var b strings.Builder
	b.Grow(192)
	b.WriteString(`SELECT `)
	b.WriteString(deliveryColumns)
	b.WriteString(` FROM integration_deliveries WHERE source <> 'manual'`)
	args := make([]any, 0, 2)
	if factoryID != "" {
		args = append(args, factoryID)
		fmt.Fprintf(&b, ` AND factory_id = $%d`, len(args))
	}
	if source != "" {
		args = append(args, source)
		fmt.Fprintf(&b, ` AND source = $%d`, len(args))
	}
	if !includeTest {
		b.WriteString(` AND is_test = FALSE`)
	}
	b.WriteString(` ORDER BY received_at DESC LIMIT 1`)
	return b.String(), args
}

// LastDelivery returns the most recent non-manual delivery for (factoryID, source).
func (s *PostgresDeliveryStore) LastDelivery(ctx context.Context, factoryID, source string, includeTest bool) (Delivery, error) {
	query, args := buildLastDeliveryQuery(factoryID, source, includeTest)
	d, err := scanDelivery(s.db().QueryRow(ctx, query, args...))
	if errors.Is(err, pgx.ErrNoRows) {
		return Delivery{}, ErrDeliveryNotFound
	}
	return d, err
}

func (s *PostgresDeliveryStore) Retention(ctx context.Context, olderThan time.Time, keepRejectedDays int) (int64, error) {
	cutoff := time.Now().Add(-time.Duration(keepRejectedDays) * 24 * time.Hour)
	tag, err := s.db().Exec(ctx, `DELETE FROM integration_deliveries
		WHERE received_at < $1 AND (signature_ok = TRUE OR received_at < $2)`,
		olderThan, cutoff)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

func joinSets(sets []string) string {
	out := make([]string, 0, len(sets))
	for _, s := range sets {
		if s != "" {
			out = append(out, s)
		}
	}
	return joinComma(out)
}

func joinComma(s []string) string {
	res := ""
	for i, x := range s {
		if i > 0 {
			res += ", "
		}
		res += x
	}
	return res
}

func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func nullableTime(t time.Time) any {
	if t.IsZero() {
		return nil
	}
	return t.UTC()
}

func deref(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func jsonArray(items []string) []byte {
	if items == nil {
		return []byte("[]")
	}
	b, _ := json.Marshal(items)
	return b
}
