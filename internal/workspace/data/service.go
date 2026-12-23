package data

import (
	"context"
	"encoding/csv"
	"errors"
	"io"
	"strings"
	"time"

	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/workspace"
)

// Service provides workspace-scoped table/field/record CRUD and CSV import.
type Service struct {
	Store Store
	Now   func() time.Time
}

func (s *Service) clock() time.Time {
	if s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

func validSlug(slug string) bool {
	if len(slug) == 0 || len(slug) > 64 || slug[0] < 'a' || slug[0] > 'z' {
		return false
	}
	for i := 1; i < len(slug); i++ {
		c := slug[i]
		if !((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_') {
			return false
		}
	}
	return true
}

func validName(name string) bool {
	return validSlug(name)
}

// authorize enforces workspace membership and optional table access_policy.
// Missing/unauthorized resources are reported as ErrNotFound (404) so cross-
// workspace existence is never leaked.
func authorize(p auth.Principal, workspaceID string, t Table, write bool) error {
	if workspaceID == "" || !p.HasWorkspaceAccess(workspaceID) {
		return ErrNotFound
	}
	key := "read_roles"
	if write {
		key = "write_roles"
	}
	raw, ok := t.AccessPolicy[key]
	if !ok || raw == nil {
		return nil
	}
	allowed := []string{}
	switch v := raw.(type) {
	case []string:
		allowed = v
	case []any:
		for _, item := range v {
			if s, ok := item.(string); ok {
				allowed = append(allowed, s)
			}
		}
	}
	if len(allowed) == 0 {
		return nil
	}
	groups := map[string]bool{}
	for _, g := range p.Groups {
		groups[g] = true
	}
	for _, f := range p.Flags {
		groups[f] = true
	}
	for _, role := range allowed {
		if groups[role] || p.ID == role {
			return nil
		}
	}
	return ErrForbidden
}

func (s *Service) CreateTable(ctx context.Context, p auth.Principal, workspaceID, slug, displayName string, policy map[string]any) (Table, error) {
	if !validSlug(slug) || !p.HasWorkspaceAccess(workspaceID) {
		return Table{}, ErrInvalidInput
	}
	if policy == nil {
		policy = map[string]any{}
	}
	id, err := workspace.NewID("wtbl_")
	if err != nil {
		return Table{}, err
	}
	t := Table{
		ID: id, WorkspaceID: workspaceID, Slug: slug, DisplayName: displayName,
		SchemaVersion: 1, AccessPolicy: policy, CreatedAt: s.clock(),
	}
	if err := s.Store.CreateTable(ctx, t); err != nil {
		return Table{}, err
	}
	return t, nil
}

func (s *Service) GetTable(ctx context.Context, p auth.Principal, workspaceID, slug string) (Table, error) {
	t, err := s.Store.GetTable(ctx, workspaceID, slug)
	if err != nil {
		return Table{}, ErrNotFound
	}
	if err := authorize(p, workspaceID, t, false); err != nil {
		return Table{}, err
	}
	return t, nil
}

func (s *Service) ListTables(ctx context.Context, p auth.Principal, workspaceID string) ([]Table, error) {
	if !p.HasWorkspaceAccess(workspaceID) {
		return nil, ErrNotFound
	}
	all, err := s.Store.ListTables(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	out := []Table{}
	for _, t := range all {
		if authorize(p, workspaceID, t, false) == nil {
			out = append(out, t)
		}
	}
	return out, nil
}

func (s *Service) DeleteTable(ctx context.Context, p auth.Principal, workspaceID, slug string) error {
	t, err := s.GetTable(ctx, p, workspaceID, slug)
	if err != nil {
		return err
	}
	if err := authorize(p, workspaceID, t, true); err != nil {
		return err
	}
	return s.Store.DeleteTable(ctx, workspaceID, t.ID)
}

func (s *Service) CreateField(ctx context.Context, p auth.Principal, workspaceID, slug string, f Field) (Field, error) {
	t, err := s.GetTable(ctx, p, workspaceID, slug)
	if err != nil {
		return Field{}, err
	}
	if err := authorize(p, workspaceID, t, true); err != nil {
		return Field{}, err
	}
	if !validName(f.Name) || !ValidFieldType(f.FieldType) {
		return Field{}, ErrInvalidInput
	}
	id, err := workspace.NewID("wfld_")
	if err != nil {
		return Field{}, err
	}
	f.ID = id
	f.TableID = t.ID
	if f.Config == nil {
		f.Config = map[string]any{}
	}
	if f.FieldType == "ai_autofill" {
		f.Config = NormalizeAIFieldConfig(f.Config)
	}
	if err := s.Store.CreateField(ctx, f); err != nil {
		return Field{}, err
	}
	return f, nil
}

func (s *Service) ListFields(ctx context.Context, p auth.Principal, workspaceID, slug string) ([]Field, error) {
	t, err := s.GetTable(ctx, p, workspaceID, slug)
	if err != nil {
		return nil, err
	}
	return s.Store.ListFields(ctx, t.ID)
}

func (s *Service) DeleteField(ctx context.Context, p auth.Principal, workspaceID, slug, fieldID string) error {
	t, err := s.GetTable(ctx, p, workspaceID, slug)
	if err != nil {
		return err
	}
	if err := authorize(p, workspaceID, t, true); err != nil {
		return err
	}
	return s.Store.DeleteField(ctx, t.ID, fieldID)
}

func (s *Service) requiredFields(fields []Field) []string {
	out := []string{}
	for _, f := range fields {
		if f.Required && !IsDeterministicType(f.FieldType) {
			out = append(out, f.Name)
		}
	}
	return out
}

func (s *Service) validateData(fields []Field, data map[string]any) error {
	for _, name := range s.requiredFields(fields) {
		v, ok := data[name]
		if !ok || v == nil || v == "" {
			return ErrInvalidInput
		}
	}
	return nil
}

func hasDeterministicFields(fields []Field) bool {
	for _, f := range fields {
		if IsDeterministicType(f.FieldType) {
			return true
		}
	}
	return false
}

func (s *Service) compute(ctx context.Context, fields []Field, r Record, data map[string]any, all []Record) map[string]any {
	merged := cloneMap(data)
	if !hasDeterministicFields(fields) {
		return merged
	}
	r.Data = cloneMap(data)
	computed := ComputeDeterministic(fields, r, all, func(tableID, fieldID string) int64 {
		n, err := s.Store.NextAutoID(ctx, tableID, fieldID)
		if err != nil {
			return 1
		}
		return n
	})
	for k, v := range computed {
		merged[k] = v
	}
	return merged
}

// CreateRecord writes ws_records + ws_change_outbox in one transaction.
func (s *Service) CreateRecord(ctx context.Context, p auth.Principal, workspaceID, slug string, input map[string]any) (Record, error) {
	t, err := s.GetTable(ctx, p, workspaceID, slug)
	if err != nil {
		return Record{}, err
	}
	if err := authorize(p, workspaceID, t, true); err != nil {
		return Record{}, err
	}
	fields, err := s.Store.ListFields(ctx, t.ID)
	if err != nil {
		return Record{}, err
	}
	data := cloneMap(input)
	if err := s.validateData(fields, data); err != nil {
		return Record{}, err
	}
	id, err := workspace.NewID("wrec_")
	if err != nil {
		return Record{}, err
	}
	now := s.clock()
	r := Record{
		ID: id, WorkspaceID: workspaceID, TableID: t.ID,
		Version: 1, CreatedBy: p.ID, UpdatedBy: p.ID, CreatedAt: now, UpdatedAt: now,
	}
	var existing []Record
	if hasDeterministicFields(fields) {
		existing, _ = s.Store.ListRecords(ctx, workspaceID, t.ID)
	}
	r.Data = s.compute(ctx, fields, r, data, existing)
	out := OutboxRow{
		WorkspaceID: workspaceID, TableID: t.ID, TableSlug: t.Slug,
		RecordID: r.ID, Op: "insert", NewData: cloneMap(r.Data), CreatedAt: now,
	}
	return s.Store.CreateRecord(ctx, r, out)
}

// UpdateRecord writes ws_records + ws_change_outbox in one transaction.
func (s *Service) UpdateRecord(ctx context.Context, p auth.Principal, workspaceID, slug, recordID string, patch map[string]any, skipAIFields bool) (Record, error) {
	t, err := s.GetTable(ctx, p, workspaceID, slug)
	if err != nil {
		return Record{}, err
	}
	if err := authorize(p, workspaceID, t, true); err != nil {
		return Record{}, err
	}
	old, err := s.Store.GetRecord(ctx, workspaceID, t.ID, recordID)
	if err != nil {
		return Record{}, ErrNotFound
	}
	fields, err := s.Store.ListFields(ctx, t.ID)
	if err != nil {
		return Record{}, err
	}
	merged := cloneMap(old.Data)
	for k, v := range patch {
		merged[k] = v
	}
	if err := s.validateData(fields, merged); err != nil {
		return Record{}, err
	}
	var existing []Record
	if hasDeterministicFields(fields) {
		existing, _ = s.Store.ListRecords(ctx, workspaceID, t.ID)
	}
	r := old
	r.Data = s.compute(ctx, fields, r, merged, existing)
	r.Version = old.Version + 1
	r.UpdatedBy = p.ID
	r.UpdatedAt = s.clock()
	out := OutboxRow{
		WorkspaceID: workspaceID, TableID: t.ID, TableSlug: t.Slug,
		RecordID: r.ID, Op: "update", PreviousData: cloneMap(old.Data),
		NewData: cloneMap(r.Data), SkipAIFields: skipAIFields, CreatedAt: r.UpdatedAt,
	}
	return s.Store.UpdateRecord(ctx, r, out)
}

func (s *Service) DeleteRecord(ctx context.Context, p auth.Principal, workspaceID, slug, recordID string) error {
	t, err := s.GetTable(ctx, p, workspaceID, slug)
	if err != nil {
		return err
	}
	if err := authorize(p, workspaceID, t, true); err != nil {
		return err
	}
	old, err := s.Store.GetRecord(ctx, workspaceID, t.ID, recordID)
	if err != nil {
		return ErrNotFound
	}
	now := s.clock()
	out := OutboxRow{
		WorkspaceID: workspaceID, TableID: t.ID, TableSlug: t.Slug,
		RecordID: recordID, Op: "delete", PreviousData: cloneMap(old.Data), CreatedAt: now,
	}
	return s.Store.DeleteRecord(ctx, workspaceID, t.ID, recordID, out)
}

func (s *Service) GetRecord(ctx context.Context, p auth.Principal, workspaceID, slug, recordID string) (Record, error) {
	t, err := s.GetTable(ctx, p, workspaceID, slug)
	if err != nil {
		return Record{}, err
	}
	r, err := s.Store.GetRecord(ctx, workspaceID, t.ID, recordID)
	if err != nil {
		return Record{}, ErrNotFound
	}
	return r, nil
}

func (s *Service) ListRecords(ctx context.Context, p auth.Principal, workspaceID, slug string) ([]Record, error) {
	t, err := s.GetTable(ctx, p, workspaceID, slug)
	if err != nil {
		return nil, err
	}
	return s.Store.ListRecords(ctx, workspaceID, t.ID)
}

// ImportCSV imports up to 10,000 rows into an existing table (Z1). Rows are
// written together with their outbox entries; header names must match fields.
func (s *Service) ImportCSV(ctx context.Context, p auth.Principal, workspaceID, slug string, r io.Reader) (int, error) {
	t, err := s.GetTable(ctx, p, workspaceID, slug)
	if err != nil {
		return 0, err
	}
	if err := authorize(p, workspaceID, t, true); err != nil {
		return 0, err
	}
	fields, err := s.Store.ListFields(ctx, t.ID)
	if err != nil {
		return 0, err
	}
	known := map[string]bool{}
	for _, f := range fields {
		known[f.Name] = true
	}
	cr := csv.NewReader(r)
	cr.FieldsPerRecord = -1
	header, err := cr.Read()
	if err != nil {
		return 0, ErrInvalidInput
	}
	for i, h := range header {
		header[i] = strings.TrimSpace(h)
		if !known[header[i]] {
			return 0, ErrInvalidInput
		}
	}
	now := s.clock()
	records := []Record{}
	outbox := []OutboxRow{}
	var existing []Record
	if hasDeterministicFields(fields) {
		existing, _ = s.Store.ListRecords(ctx, workspaceID, t.ID)
	}
	for {
		cols, err := cr.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return 0, ErrInvalidInput
		}
		if len(records) >= MaxCSVRecords {
			return 0, ErrCSVTooLarge
		}
		entry := map[string]any{}
		for i, h := range header {
			if i < len(cols) && cols[i] != "" {
				entry[h] = cols[i]
			}
		}
		id, err := workspace.NewID("wrec_")
		if err != nil {
			return 0, err
		}
		rec := Record{
			ID: id, WorkspaceID: workspaceID, TableID: t.ID,
			Version: 1, CreatedBy: p.ID, UpdatedBy: p.ID, CreatedAt: now, UpdatedAt: now,
		}
		if err := s.validateData(fields, entry); err != nil {
			return 0, err
		}
		rec.Data = s.compute(ctx, fields, rec, entry, existing)
		records = append(records, rec)
		existing = append(existing, rec)
		outbox = append(outbox, OutboxRow{
			WorkspaceID: workspaceID, TableID: t.ID, TableSlug: t.Slug,
			RecordID: rec.ID, Op: "insert", NewData: cloneMap(rec.Data), CreatedAt: now,
		})
	}
	if len(records) == 0 {
		return 0, nil
	}
	if err := s.Store.BulkInsertRecords(ctx, records, outbox); err != nil {
		return 0, err
	}
	return len(records), nil
}
