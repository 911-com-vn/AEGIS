// Package data implements F21 Workspace Dynamic Database (F21-D1/D5/D8).
//
// Tables, fields and records are scoped by workspace_id and stored in a shared
// JSONB data plane (0023.ws_tables / ws_fields / ws_records). Deterministic
// field kinds are computed with zero tokens; ai_autofill is opt-in with a
// "tier:mini" default, auto_run=false and a 3-5 record test-sample gate.
// Every record write commits together with its ws_change_outbox row, and async
// AI/webhook failures never roll back the record.
package data

import (
	"context"
	"errors"
	"time"
)

const (
	MaxCSVRecords  = 10000
	MaxTestSample  = 5
	DefaultAIModel = "tier:mini"
)

var (
	ErrNotFound      = errors.New("not_found")
	ErrInvalidInput  = errors.New("data.invalid_input")
	ErrForbidden     = errors.New("data.forbidden")
	ErrCSVTooLarge   = errors.New("data.csv_too_large")
	ErrSampleTooMany = errors.New("data.test_sample_limit")
	ErrFieldNotFound = errors.New("data.field_not_found")
)

var deterministicTypes = map[string]bool{
	"formula": true, "lookup": true, "rollup": true, "user": true, "auto_id": true,
}

var validFieldTypes = map[string]bool{
	"text": true, "number": true, "boolean": true, "date": true, "select": true,
	"link": true, "lookup": true, "rollup": true, "formula": true, "user": true,
	"auto_id": true, "file": true, "ai_autofill": true,
}

// IsDeterministicType reports whether a field kind is computed without tokens.
func IsDeterministicType(t string) bool { return deterministicTypes[t] }

func ValidFieldType(t string) bool { return validFieldTypes[t] }

// Table mirrors 0023.ws_tables.
type Table struct {
	ID            string         `json:"id"`
	WorkspaceID   string         `json:"workspace_id"`
	Slug          string         `json:"slug"`
	DisplayName   string         `json:"display_name"`
	SchemaVersion int            `json:"schema_version"`
	AccessPolicy  map[string]any `json:"access_policy"`
	CreatedAt     time.Time      `json:"created_at"`
}

// Field mirrors 0023.ws_fields.
type Field struct {
	ID        string         `json:"id"`
	TableID   string         `json:"table_id"`
	Name      string         `json:"name"`
	FieldType string         `json:"field_type"`
	Config    map[string]any `json:"config"`
	Required  bool           `json:"required"`
}

// Record mirrors 0023.ws_records.
type Record struct {
	ID          string         `json:"id"`
	WorkspaceID string         `json:"workspace_id"`
	TableID     string         `json:"table_id"`
	Data        map[string]any `json:"data"`
	Version     int            `json:"version"`
	CreatedBy   string         `json:"created_by"`
	UpdatedBy   string         `json:"updated_by"`
	CreatedAt   time.Time      `json:"created_at"`
	UpdatedAt   time.Time      `json:"updated_at"`
}

// OutboxRow mirrors 0023.ws_change_outbox.
type OutboxRow struct {
	ID            int64          `json:"id"`
	WorkspaceID   string         `json:"workspace_id"`
	TableID       string         `json:"table_id"`
	TableSlug     string         `json:"table_slug"`
	RecordID      string         `json:"record_id"`
	Op            string         `json:"op"`
	PreviousData  map[string]any `json:"previous_data,omitempty"`
	NewData       map[string]any `json:"new_data,omitempty"`
	SkipAIFields  bool           `json:"skip_ai_fields"`
	ProcessedAt   *time.Time     `json:"processed_at,omitempty"`
	CreatedAt     time.Time      `json:"created_at"`
}

// ChangeEvent is dispatched to F19 automation / outbound webhooks from outbox.
type ChangeEvent struct {
	WorkspaceID  string         `json:"workspace_id"`
	TableSlug    string         `json:"table_slug"`
	RecordID     string         `json:"record_id"`
	Op           string         `json:"op"`
	EventType    string         `json:"event_type"` // db.record.insert|update|delete
	PreviousData map[string]any `json:"previous_data,omitempty"`
	NewData      map[string]any `json:"new_data,omitempty"`
	SkipAIFields bool           `json:"skip_ai_fields"`
}

func (r OutboxRow) ChangeEvent() ChangeEvent {
	return ChangeEvent{
		WorkspaceID: r.WorkspaceID, TableSlug: r.TableSlug, RecordID: r.RecordID,
		Op: r.Op, EventType: "db.record." + r.Op,
		PreviousData: r.PreviousData, NewData: r.NewData, SkipAIFields: r.SkipAIFields,
	}
}

// WorkspaceData is the full logical dump of one workspace (used by backups).
type WorkspaceData struct {
	Tables  []Table     `json:"tables"`
	Fields  []Field     `json:"fields"`
	Records []Record    `json:"records"`
	Outbox  []OutboxRow `json:"outbox,omitempty"`
}

// Store is implemented by MemoryStore and PostgresStore. All record writes
// atomically insert their outbox row in the same transaction.
type Store interface {
	CreateTable(ctx context.Context, t Table) error
	GetTable(ctx context.Context, workspaceID, slug string) (Table, error)
	GetTableByID(ctx context.Context, workspaceID, tableID string) (Table, error)
	ListTables(ctx context.Context, workspaceID string) ([]Table, error)
	DeleteTable(ctx context.Context, workspaceID, tableID string) error

	CreateField(ctx context.Context, f Field) error
	ListFields(ctx context.Context, tableID string) ([]Field, error)
	UpdateFieldConfig(ctx context.Context, tableID, fieldID string, cfg map[string]any) error
	DeleteField(ctx context.Context, tableID, fieldID string) error

	CreateRecord(ctx context.Context, r Record, out OutboxRow) (Record, error)
	UpdateRecord(ctx context.Context, r Record, out OutboxRow) (Record, error)
	DeleteRecord(ctx context.Context, workspaceID, tableID, recordID string, out OutboxRow) error
	BulkInsertRecords(ctx context.Context, records []Record, outbox []OutboxRow) error
	GetRecord(ctx context.Context, workspaceID, tableID, recordID string) (Record, error)
	ListRecords(ctx context.Context, workspaceID, tableID string) ([]Record, error)
	NextAutoID(ctx context.Context, tableID, fieldID string) (int64, error)

	LoadWorkspace(ctx context.Context, workspaceID string) (WorkspaceData, error)
	ReplaceWorkspace(ctx context.Context, workspaceID string, d WorkspaceData) error
	ReplaceOutbox(ctx context.Context, workspaceID string, rows []OutboxRow) error

	PendingOutbox(ctx context.Context, limit int) ([]OutboxRow, error)
	MarkOutboxProcessed(ctx context.Context, id int64) error
}

// NormalizeAIFieldConfig applies F21-D8 defaults: model="tier:mini", auto_run=false.
func NormalizeAIFieldConfig(cfg map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range cfg {
		out[k] = v
	}
	if model, _ := out["model"].(string); model == "" {
		out["model"] = DefaultAIModel
	}
	if _, ok := out["auto_run"]; !ok {
		out["auto_run"] = false
	}
	return out
}

func AIFieldAutoRun(f Field) bool {
	v, _ := f.Config["auto_run"].(bool)
	return v
}

func AIFieldModel(f Field) string {
	m, _ := f.Config["model"].(string)
	if m == "" {
		return DefaultAIModel
	}
	return m
}

func AIFieldTriggerFields(f Field) []string {
	raw, _ := f.Config["trigger_fields"].([]any)
	out := make([]string, 0, len(raw))
	for _, v := range raw {
		if s, ok := v.(string); ok {
			out = append(out, s)
		}
	}
	return out
}
