package data

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func cloneMap(m map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range m {
		out[k] = v
	}
	return out
}

func mustJSON(v any) []byte {
	if v == nil {
		return []byte("{}")
	}
	b, err := json.Marshal(v)
	if err != nil {
		return []byte("{}")
	}
	return b
}

// MemoryStore is the deterministic in-memory implementation of Store.
// Record writes and their outbox rows are applied under a single mutex lock.
type MemoryStore struct {
	mu      sync.Mutex
	tables  map[string]Table              // ws\x00id -> table
	slugs   map[string]string             // ws\x00slug -> table id
	fields  map[string][]Field            // tableID -> fields
	records map[string]Record             // ws\x00tableID\x00id -> record
	outbox  []OutboxRow
	nextOut int64
	seqs    map[string]int64 // tableID\x00fieldID -> last auto_id
	now     func() time.Time
}

func NewMemoryStore() *MemoryStore {
	return &MemoryStore{
		tables: map[string]Table{}, slugs: map[string]string{},
		fields: map[string][]Field{}, records: map[string]Record{},
		seqs: map[string]int64{}, now: time.Now,
	}
}

func wsKey(parts ...string) string {
	out := ""
	for i, p := range parts {
		if i > 0 {
			out += "\x00"
		}
		out += p
	}
	return out
}

func (s *MemoryStore) clock() time.Time {
	if s.now != nil {
		return s.now().UTC()
	}
	return time.Now().UTC()
}

func (s *MemoryStore) CreateTable(_ context.Context, t Table) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := wsKey(t.WorkspaceID, t.Slug)
	if _, ok := s.slugs[k]; ok {
		return ErrInvalidInput
	}
	if t.CreatedAt.IsZero() {
		t.CreatedAt = s.clock()
	}
	if t.SchemaVersion < 1 {
		t.SchemaVersion = 1
	}
	if t.AccessPolicy == nil {
		t.AccessPolicy = map[string]any{}
	}
	s.tables[wsKey(t.WorkspaceID, t.ID)] = t
	s.slugs[k] = t.ID
	return nil
}

func (s *MemoryStore) GetTable(_ context.Context, ws, slug string) (Table, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	id, ok := s.slugs[wsKey(ws, slug)]
	if !ok {
		return Table{}, ErrNotFound
	}
	t, ok := s.tables[wsKey(ws, id)]
	if !ok {
		return Table{}, ErrNotFound
	}
	return t, nil
}

func (s *MemoryStore) GetTableByID(_ context.Context, ws, tableID string) (Table, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.tables[wsKey(ws, tableID)]
	if !ok {
		return Table{}, ErrNotFound
	}
	return t, nil
}

func (s *MemoryStore) ListTables(_ context.Context, ws string) ([]Table, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []Table{}
	for _, t := range s.tables {
		if t.WorkspaceID == ws {
			out = append(out, t)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Slug < out[j].Slug })
	return out, nil
}

func (s *MemoryStore) DeleteTable(_ context.Context, ws, tableID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.tables[wsKey(ws, tableID)]
	if !ok {
		return ErrNotFound
	}
	delete(s.tables, wsKey(ws, tableID))
	delete(s.slugs, wsKey(ws, t.Slug))
	delete(s.fields, tableID)
	for k, r := range s.records {
		if r.WorkspaceID == ws && r.TableID == tableID {
			delete(s.records, k)
		}
	}
	return nil
}

func (s *MemoryStore) CreateField(_ context.Context, f Field) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, existing := range s.fields[f.TableID] {
		if existing.Name == f.Name {
			return ErrInvalidInput
		}
	}
	if f.Config == nil {
		f.Config = map[string]any{}
	}
	s.fields[f.TableID] = append(s.fields[f.TableID], f)
	return nil
}

func (s *MemoryStore) ListFields(_ context.Context, tableID string) ([]Field, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := append([]Field(nil), s.fields[tableID]...)
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func (s *MemoryStore) UpdateFieldConfig(_ context.Context, tableID, fieldID string, cfg map[string]any) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.fields[tableID] {
		if s.fields[tableID][i].ID == fieldID {
			s.fields[tableID][i].Config = cloneMap(cfg)
			return nil
		}
	}
	return ErrFieldNotFound
}

func (s *MemoryStore) DeleteField(_ context.Context, tableID, fieldID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	list := s.fields[tableID]
	for i, f := range list {
		if f.ID == fieldID {
			s.fields[tableID] = append(list[:i], list[i+1:]...)
			return nil
		}
	}
	return ErrFieldNotFound
}

func (s *MemoryStore) appendOutboxLocked(out OutboxRow) {
	s.nextOut++
	out.ID = s.nextOut
	if out.CreatedAt.IsZero() {
		out.CreatedAt = s.clock()
	}
	s.outbox = append(s.outbox, out)
}

func (s *MemoryStore) CreateRecord(_ context.Context, r Record, out OutboxRow) (Record, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := wsKey(r.WorkspaceID, r.TableID, r.ID)
	if _, ok := s.records[k]; ok {
		return Record{}, ErrInvalidInput
	}
	if r.CreatedAt.IsZero() {
		r.CreatedAt = s.clock()
		r.UpdatedAt = r.CreatedAt
	}
	if r.Version < 1 {
		r.Version = 1
	}
	r.Data = cloneMap(r.Data)
	s.records[k] = r
	s.appendOutboxLocked(out)
	return r, nil
}

func (s *MemoryStore) UpdateRecord(_ context.Context, r Record, out OutboxRow) (Record, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := wsKey(r.WorkspaceID, r.TableID, r.ID)
	old, ok := s.records[k]
	if !ok {
		return Record{}, ErrNotFound
	}
	if r.Version <= old.Version {
		return Record{}, ErrInvalidInput
	}
	if r.UpdatedAt.IsZero() {
		r.UpdatedAt = s.clock()
	}
	r.CreatedAt = old.CreatedAt
	r.Data = cloneMap(r.Data)
	s.records[k] = r
	s.appendOutboxLocked(out)
	return r, nil
}

func (s *MemoryStore) DeleteRecord(_ context.Context, ws, tableID, recordID string, out OutboxRow) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := wsKey(ws, tableID, recordID)
	if _, ok := s.records[k]; !ok {
		return ErrNotFound
	}
	delete(s.records, k)
	s.appendOutboxLocked(out)
	return nil
}

func (s *MemoryStore) BulkInsertRecords(_ context.Context, records []Record, outbox []OutboxRow) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, r := range records {
		k := wsKey(r.WorkspaceID, r.TableID, r.ID)
		if _, ok := s.records[k]; ok {
			return ErrInvalidInput
		}
	}
	for i := range records {
		r := records[i]
		if r.CreatedAt.IsZero() {
			r.CreatedAt = s.clock()
			r.UpdatedAt = r.CreatedAt
		}
		r.Data = cloneMap(r.Data)
		s.records[wsKey(r.WorkspaceID, r.TableID, r.ID)] = r
	}
	for _, out := range outbox {
		s.appendOutboxLocked(out)
	}
	return nil
}

func (s *MemoryStore) GetRecord(_ context.Context, ws, tableID, recordID string) (Record, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.records[wsKey(ws, tableID, recordID)]
	if !ok {
		return Record{}, ErrNotFound
	}
	r.Data = cloneMap(r.Data)
	return r, nil
}

func (s *MemoryStore) ListRecords(_ context.Context, ws, tableID string) ([]Record, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []Record{}
	for _, r := range s.records {
		if r.WorkspaceID == ws && r.TableID == tableID {
			r.Data = cloneMap(r.Data)
			out = append(out, r)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

func (s *MemoryStore) NextAutoID(_ context.Context, tableID, fieldID string) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := wsKey(tableID, fieldID)
	s.seqs[k]++
	return s.seqs[k], nil
}

func (s *MemoryStore) LoadWorkspace(_ context.Context, ws string) (WorkspaceData, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d := WorkspaceData{}
	for _, t := range s.tables {
		if t.WorkspaceID == ws {
			d.Tables = append(d.Tables, t)
		}
	}
	for _, t := range d.Tables {
		d.Fields = append(d.Fields, s.fields[t.ID]...)
	}
	for _, r := range s.records {
		if r.WorkspaceID == ws {
			r.Data = cloneMap(r.Data)
			d.Records = append(d.Records, r)
		}
	}
	sort.Slice(d.Tables, func(i, j int) bool { return d.Tables[i].ID < d.Tables[j].ID })
	sort.Slice(d.Fields, func(i, j int) bool { return d.Fields[i].ID < d.Fields[j].ID })
	sort.Slice(d.Records, func(i, j int) bool { return d.Records[i].ID < d.Records[j].ID })
	for _, o := range s.outbox {
		if o.WorkspaceID == ws {
			d.Outbox = append(d.Outbox, o)
		}
	}
	return d, nil
}

func (s *MemoryStore) clearWorkspaceLocked(ws string) {
	for k, t := range s.tables {
		if t.WorkspaceID == ws {
			delete(s.slugs, wsKey(ws, t.Slug))
			delete(s.tables, k)
			delete(s.fields, t.ID)
		}
	}
	for k, r := range s.records {
		if r.WorkspaceID == ws {
			delete(s.records, k)
		}
	}
	kept := []OutboxRow{}
	for _, o := range s.outbox {
		if o.WorkspaceID != ws {
			kept = append(kept, o)
		}
	}
	s.outbox = kept
}

func (s *MemoryStore) ReplaceWorkspace(_ context.Context, ws string, d WorkspaceData) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.clearWorkspaceLocked(ws)
	for _, t := range d.Tables {
		if t.WorkspaceID != ws {
			return ErrInvalidInput
		}
		s.tables[wsKey(ws, t.ID)] = t
		s.slugs[wsKey(ws, t.Slug)] = t.ID
	}
	for _, f := range d.Fields {
		s.fields[f.TableID] = append(s.fields[f.TableID], f)
	}
	for _, r := range d.Records {
		if r.WorkspaceID != ws {
			return ErrInvalidInput
		}
		r.Data = cloneMap(r.Data)
		s.records[wsKey(ws, r.TableID, r.ID)] = r
	}
	for _, o := range d.Outbox {
		if o.WorkspaceID != ws {
			return ErrInvalidInput
		}
		s.appendOutboxLocked(o)
	}
	return nil
}

func (s *MemoryStore) ReplaceOutbox(_ context.Context, ws string, rows []OutboxRow) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	kept := []OutboxRow{}
	for _, o := range s.outbox {
		if o.WorkspaceID != ws {
			kept = append(kept, o)
		}
	}
	s.outbox = kept
	for _, o := range rows {
		if o.WorkspaceID != ws {
			return ErrInvalidInput
		}
		s.appendOutboxLocked(o)
	}
	return nil
}

func (s *MemoryStore) PendingOutbox(_ context.Context, limit int) ([]OutboxRow, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []OutboxRow{}
	for _, o := range s.outbox {
		if o.ProcessedAt == nil {
			out = append(out, o)
			if limit > 0 && len(out) >= limit {
				break
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

func (s *MemoryStore) MarkOutboxProcessed(_ context.Context, id int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.outbox {
		if s.outbox[i].ID == id {
			now := s.clock()
			s.outbox[i].ProcessedAt = &now
			return nil
		}
	}
	return ErrNotFound
}

// ---- PostgresStore --------------------------------------------------------

type PostgresStore struct{ pool *pgxpool.Pool }

func NewPostgresStore(pool *pgxpool.Pool) *PostgresStore { return &PostgresStore{pool: pool} }

type pgScanner interface{ Scan(...any) error }

func scanTable(row pgScanner) (Table, error) {
	var t Table
	var policy []byte
	err := row.Scan(&t.ID, &t.WorkspaceID, &t.Slug, &t.DisplayName, &t.SchemaVersion, &policy, &t.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Table{}, ErrNotFound
	}
	if err == nil {
		t.AccessPolicy = map[string]any{}
		_ = json.Unmarshal(policy, &t.AccessPolicy)
	}
	return t, err
}

func scanField(row pgScanner) (Field, error) {
	var f Field
	var cfg []byte
	err := row.Scan(&f.ID, &f.TableID, &f.Name, &f.FieldType, &cfg, &f.Required)
	if errors.Is(err, pgx.ErrNoRows) {
		return Field{}, ErrFieldNotFound
	}
	if err == nil {
		f.Config = map[string]any{}
		_ = json.Unmarshal(cfg, &f.Config)
	}
	return f, err
}

func scanRecord(row pgScanner) (Record, error) {
	var r Record
	var blob []byte
	err := row.Scan(&r.ID, &r.WorkspaceID, &r.TableID, &blob, &r.Version,
		&r.CreatedBy, &r.UpdatedBy, &r.CreatedAt, &r.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Record{}, ErrNotFound
	}
	if err == nil {
		r.Data = map[string]any{}
		_ = json.Unmarshal(blob, &r.Data)
	}
	return r, err
}

func scanOutbox(row pgScanner) (OutboxRow, error) {
	var o OutboxRow
	var prev, next []byte
	err := row.Scan(&o.ID, &o.WorkspaceID, &o.TableID, &o.TableSlug, &o.RecordID,
		&o.Op, &prev, &next, &o.SkipAIFields, &o.ProcessedAt, &o.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return OutboxRow{}, ErrNotFound
	}
	if err == nil {
		if len(prev) > 0 {
			_ = json.Unmarshal(prev, &o.PreviousData)
		}
		if len(next) > 0 {
			_ = json.Unmarshal(next, &o.NewData)
		}
	}
	return o, err
}

const (
	selectTableCols  = `id, workspace_id, slug, display_name, schema_version, access_policy, created_at`
	selectFieldCols  = `id, table_id, name, field_type, config, required`
	selectRecordCols = `id, workspace_id, table_id, data, version, created_by, updated_by, created_at, updated_at`
	selectOutboxCols = `id, workspace_id, table_id, table_slug, record_id, op, previous_data, new_data, skip_ai_fields, processed_at, created_at`
)

func nullableJSON(v map[string]any) any {
	if v == nil {
		return nil
	}
	return string(mustJSON(v))
}

func (s *PostgresStore) CreateTable(ctx context.Context, t Table) error {
	_, err := s.pool.Exec(ctx, `INSERT INTO ws_tables
		(id, workspace_id, slug, display_name, schema_version, access_policy, created_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7)`,
		t.ID, t.WorkspaceID, t.Slug, t.DisplayName, t.SchemaVersion,
		string(mustJSON(t.AccessPolicy)), t.CreatedAt)
	return err
}

func (s *PostgresStore) GetTable(ctx context.Context, ws, slug string) (Table, error) {
	return scanTable(s.pool.QueryRow(ctx, `SELECT `+selectTableCols+` FROM ws_tables WHERE workspace_id=$1 AND slug=$2`, ws, slug))
}

func (s *PostgresStore) GetTableByID(ctx context.Context, ws, tableID string) (Table, error) {
	return scanTable(s.pool.QueryRow(ctx, `SELECT `+selectTableCols+` FROM ws_tables WHERE workspace_id=$1 AND id=$2`, ws, tableID))
}

func (s *PostgresStore) ListTables(ctx context.Context, ws string) ([]Table, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+selectTableCols+` FROM ws_tables WHERE workspace_id=$1 ORDER BY slug`, ws)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Table{}
	for rows.Next() {
		t, e := scanTable(rows)
		if e != nil {
			return nil, e
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *PostgresStore) DeleteTable(ctx context.Context, ws, tableID string) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM ws_tables WHERE workspace_id=$1 AND id=$2`, ws, tableID)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return err
}

func (s *PostgresStore) CreateField(ctx context.Context, f Field) error {
	_, err := s.pool.Exec(ctx, `INSERT INTO ws_fields (id, table_id, name, field_type, config, required)
		VALUES ($1,$2,$3,$4,$5,$6)`, f.ID, f.TableID, f.Name, f.FieldType,
		string(mustJSON(f.Config)), f.Required)
	return err
}

func (s *PostgresStore) ListFields(ctx context.Context, tableID string) ([]Field, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+selectFieldCols+` FROM ws_fields WHERE table_id=$1 ORDER BY name`, tableID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Field{}
	for rows.Next() {
		f, e := scanField(rows)
		if e != nil {
			return nil, e
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

func (s *PostgresStore) UpdateFieldConfig(ctx context.Context, tableID, fieldID string, cfg map[string]any) error {
	tag, err := s.pool.Exec(ctx, `UPDATE ws_fields SET config=$3 WHERE table_id=$1 AND id=$2`,
		tableID, fieldID, string(mustJSON(cfg)))
	if err == nil && tag.RowsAffected() == 0 {
		return ErrFieldNotFound
	}
	return err
}

func (s *PostgresStore) DeleteField(ctx context.Context, tableID, fieldID string) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM ws_fields WHERE table_id=$1 AND id=$2`, tableID, fieldID)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrFieldNotFound
	}
	return err
}

func insertOutboxTx(ctx context.Context, tx pgx.Tx, out OutboxRow) error {
	_, err := tx.Exec(ctx, `INSERT INTO ws_change_outbox
		(workspace_id, table_id, table_slug, record_id, op, previous_data, new_data, skip_ai_fields, created_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)`,
		out.WorkspaceID, out.TableID, out.TableSlug, out.RecordID, out.Op,
		nullableJSON(out.PreviousData), nullableJSON(out.NewData), out.SkipAIFields, out.CreatedAt)
	return err
}

func (s *PostgresStore) CreateRecord(ctx context.Context, r Record, out OutboxRow) (Record, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Record{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	_, err = tx.Exec(ctx, `INSERT INTO ws_records
		(id, workspace_id, table_id, data, version, created_by, updated_by, created_at, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)`,
		r.ID, r.WorkspaceID, r.TableID, string(mustJSON(r.Data)), r.Version,
		r.CreatedBy, r.UpdatedBy, r.CreatedAt, r.UpdatedAt)
	if err != nil {
		return Record{}, err
	}
	if err := insertOutboxTx(ctx, tx, out); err != nil {
		return Record{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Record{}, err
	}
	return r, nil
}

func (s *PostgresStore) UpdateRecord(ctx context.Context, r Record, out OutboxRow) (Record, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Record{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	tag, err := tx.Exec(ctx, `UPDATE ws_records SET data=$4, version=$5, updated_by=$6, updated_at=$7
		WHERE id=$1 AND workspace_id=$2 AND table_id=$3 AND version < $5`,
		r.ID, r.WorkspaceID, r.TableID, string(mustJSON(r.Data)), r.Version, r.UpdatedBy, r.UpdatedAt)
	if err != nil {
		return Record{}, err
	}
	if tag.RowsAffected() == 0 {
		return Record{}, ErrNotFound
	}
	if err := insertOutboxTx(ctx, tx, out); err != nil {
		return Record{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Record{}, err
	}
	return r, nil
}

func (s *PostgresStore) DeleteRecord(ctx context.Context, ws, tableID, recordID string, out OutboxRow) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	tag, err := tx.Exec(ctx, `DELETE FROM ws_records WHERE id=$1 AND workspace_id=$2 AND table_id=$3`,
		recordID, ws, tableID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	if err := insertOutboxTx(ctx, tx, out); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func queueOutboxBatch(b *pgx.Batch, out OutboxRow) {
	b.Queue(`INSERT INTO ws_change_outbox
		(workspace_id, table_id, table_slug, record_id, op, previous_data, new_data, skip_ai_fields, created_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)`,
		out.WorkspaceID, out.TableID, out.TableSlug, out.RecordID, out.Op,
		nullableJSON(out.PreviousData), nullableJSON(out.NewData), out.SkipAIFields, out.CreatedAt)
}

func execBatchTx(ctx context.Context, tx pgx.Tx, b *pgx.Batch) error {
	if b.Len() == 0 {
		return nil
	}
	br := tx.SendBatch(ctx, b)
	for i := 0; i < b.Len(); i++ {
		if _, err := br.Exec(); err != nil {
			_ = br.Close()
			return err
		}
	}
	return br.Close()
}

func (s *PostgresStore) BulkInsertRecords(ctx context.Context, records []Record, outbox []OutboxRow) error {
	if len(records) == 0 && len(outbox) == 0 {
		return nil
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	b := &pgx.Batch{}
	for _, r := range records {
		b.Queue(`INSERT INTO ws_records
			(id, workspace_id, table_id, data, version, created_by, updated_by, created_at, updated_at)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)`,
			r.ID, r.WorkspaceID, r.TableID, string(mustJSON(r.Data)), r.Version,
			r.CreatedBy, r.UpdatedBy, r.CreatedAt, r.UpdatedAt)
	}
	for _, out := range outbox {
		queueOutboxBatch(b, out)
	}
	if err := execBatchTx(ctx, tx, b); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s *PostgresStore) GetRecord(ctx context.Context, ws, tableID, recordID string) (Record, error) {
	return scanRecord(s.pool.QueryRow(ctx, `SELECT `+selectRecordCols+
		` FROM ws_records WHERE workspace_id=$1 AND table_id=$2 AND id=$3`, ws, tableID, recordID))
}

func (s *PostgresStore) ListRecords(ctx context.Context, ws, tableID string) ([]Record, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+selectRecordCols+
		` FROM ws_records WHERE workspace_id=$1 AND table_id=$2 ORDER BY id`, ws, tableID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Record{}
	for rows.Next() {
		r, e := scanRecord(rows)
		if e != nil {
			return nil, e
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *PostgresStore) NextAutoID(ctx context.Context, tableID, fieldID string) (int64, error) {
	var n int64
	err := s.pool.QueryRow(ctx,
		`INSERT INTO ws_change_outbox (workspace_id, table_id, table_slug, record_id, op, new_data, processed_at)
		 VALUES ('', $1, '', $2, 'insert', '{}', now()) RETURNING id`,
		tableID, fieldID).Scan(&n)
	if err != nil {
		return 0, err
	}
	// Use the outbox sequence as a monotonic deterministic source without
	// adding any table outside §4. Delete the sentinel row immediately.
	_, _ = s.pool.Exec(ctx, `DELETE FROM ws_change_outbox WHERE id=$1`, n)
	return n, nil
}

func (s *PostgresStore) LoadWorkspace(ctx context.Context, ws string) (WorkspaceData, error) {
	d := WorkspaceData{}
	rows, err := s.pool.Query(ctx, `SELECT `+selectTableCols+` FROM ws_tables WHERE workspace_id=$1 ORDER BY id`, ws)
	if err != nil {
		return d, err
	}
	for rows.Next() {
		t, e := scanTable(rows)
		if e != nil {
			rows.Close()
			return d, e
		}
		d.Tables = append(d.Tables, t)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return d, err
	}
	ids := []string{}
	for _, t := range d.Tables {
		ids = append(ids, t.ID)
	}
	if len(ids) > 0 {
		frows, err := s.pool.Query(ctx, `SELECT `+selectFieldCols+` FROM ws_fields WHERE table_id = ANY($1) ORDER BY id`, ids)
		if err != nil {
			return d, err
		}
		for frows.Next() {
			f, e := scanField(frows)
			if e != nil {
				frows.Close()
				return d, e
			}
			d.Fields = append(d.Fields, f)
		}
		frows.Close()
		if err := frows.Err(); err != nil {
			return d, err
		}
	}
	rrows, err := s.pool.Query(ctx, `SELECT `+selectRecordCols+` FROM ws_records WHERE workspace_id=$1 ORDER BY id`, ws)
	if err != nil {
		return d, err
	}
	for rrows.Next() {
		r, e := scanRecord(rrows)
		if e != nil {
			rrows.Close()
			return d, e
		}
		d.Records = append(d.Records, r)
	}
	rrows.Close()
	if err := rrows.Err(); err != nil {
		return d, err
	}
	orows, err := s.pool.Query(ctx, `SELECT `+selectOutboxCols+` FROM ws_change_outbox WHERE workspace_id=$1 ORDER BY id`, ws)
	if err != nil {
		return d, err
	}
	for orows.Next() {
		o, e := scanOutbox(orows)
		if e != nil {
			orows.Close()
			return d, e
		}
		d.Outbox = append(d.Outbox, o)
	}
	orows.Close()
	return d, orows.Err()
}

func (s *PostgresStore) ReplaceWorkspace(ctx context.Context, ws string, d WorkspaceData) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `DELETE FROM ws_records WHERE workspace_id=$1`, ws); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM ws_fields WHERE table_id IN (SELECT id FROM ws_tables WHERE workspace_id=$1)`, ws); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM ws_tables WHERE workspace_id=$1`, ws); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM ws_change_outbox WHERE workspace_id=$1`, ws); err != nil {
		return err
	}
	if err := insertWorkspaceTx(ctx, tx, ws, d); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func insertWorkspaceTx(ctx context.Context, tx pgx.Tx, ws string, d WorkspaceData) error {
	b := &pgx.Batch{}
	for _, t := range d.Tables {
		if t.WorkspaceID != ws {
			return fmt.Errorf("%w: workspace mismatch", ErrInvalidInput)
		}
		b.Queue(`INSERT INTO ws_tables
			(id, workspace_id, slug, display_name, schema_version, access_policy, created_at)
			VALUES ($1,$2,$3,$4,$5,$6,$7)`,
			t.ID, t.WorkspaceID, t.Slug, t.DisplayName, t.SchemaVersion,
			string(mustJSON(t.AccessPolicy)), t.CreatedAt)
	}
	for _, f := range d.Fields {
		b.Queue(`INSERT INTO ws_fields (id, table_id, name, field_type, config, required)
			VALUES ($1,$2,$3,$4,$5,$6)`, f.ID, f.TableID, f.Name, f.FieldType,
			string(mustJSON(f.Config)), f.Required)
	}
	for _, r := range d.Records {
		if r.WorkspaceID != ws {
			return fmt.Errorf("%w: workspace mismatch", ErrInvalidInput)
		}
		b.Queue(`INSERT INTO ws_records
			(id, workspace_id, table_id, data, version, created_by, updated_by, created_at, updated_at)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)`,
			r.ID, r.WorkspaceID, r.TableID, string(mustJSON(r.Data)), r.Version,
			r.CreatedBy, r.UpdatedBy, r.CreatedAt, r.UpdatedAt)
	}
	for _, o := range d.Outbox {
		if o.WorkspaceID != ws {
			return fmt.Errorf("%w: workspace mismatch", ErrInvalidInput)
		}
		queueOutboxBatch(b, o)
	}
	return execBatchTx(ctx, tx, b)
}

func (s *PostgresStore) ReplaceOutbox(ctx context.Context, ws string, rows []OutboxRow) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	b := &pgx.Batch{}
	b.Queue(`DELETE FROM ws_change_outbox WHERE workspace_id=$1`, ws)
	for _, o := range rows {
		if o.WorkspaceID != ws {
			return fmt.Errorf("%w: workspace mismatch", ErrInvalidInput)
		}
		queueOutboxBatch(b, o)
	}
	if err := execBatchTx(ctx, tx, b); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s *PostgresStore) PendingOutbox(ctx context.Context, limit int) ([]OutboxRow, error) {
	if limit <= 0 {
		limit = 100
	}
	rows, err := s.pool.Query(ctx, `SELECT `+selectOutboxCols+
		` FROM ws_change_outbox WHERE processed_at IS NULL ORDER BY id LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []OutboxRow{}
	for rows.Next() {
		o, e := scanOutbox(rows)
		if e != nil {
			return nil, e
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

func (s *PostgresStore) MarkOutboxProcessed(ctx context.Context, id int64) error {
	tag, err := s.pool.Exec(ctx, `UPDATE ws_change_outbox SET processed_at=now() WHERE id=$1`, id)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return err
}
