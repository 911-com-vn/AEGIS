package observability

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

var ErrIncidentNotFound = errors.New("observability: incident not found")

// ListFilter narrows GET /api/v1/incidents queries.
type ListFilter struct {
	Status         string
	Severity       string
	RootCauseLayer string
	NodeID         string
	Limit          int
}

// IncidentStore persists deduplicated incidents and resolution state.
type IncidentStore interface {
	UpsertOpen(ctx context.Context, rec IncidentRecord) (saved IncidentRecord, isNew bool, err error)
	ResolveMissing(ctx context.Context, activeFingerprints map[string]bool, now time.Time) ([]IncidentRecord, error)
	MarkNotified(ctx context.Context, id string, now time.Time) error
	List(ctx context.Context, f ListFilter) ([]IncidentRecord, error)
	Get(ctx context.Context, id string) (IncidentRecord, error)
	Ack(ctx context.Context, id string) error
	Resolve(ctx context.Context, id string, now time.Time) error
}

// MemoryStore is an in-memory IncidentStore for standalone mode and tests.
type MemoryStore struct {
	mu    sync.RWMutex
	byFP  map[string]IncidentRecord
	id2fp map[string]string
}

func NewMemoryStore() *MemoryStore {
	return &MemoryStore{
		byFP:  make(map[string]IncidentRecord),
		id2fp: make(map[string]string),
	}
}

func (m *MemoryStore) UpsertOpen(_ context.Context, rec IncidentRecord) (IncidentRecord, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if rec.ID == "" {
		rec.ID = IncidentIDFor(rec.Fingerprint)
	}
	if prev, ok := m.byFP[rec.Fingerprint]; ok {
		reopened := prev.Status == StatusResolved
		prev.Severity = rec.Severity
		prev.RootCauseLayer = rec.RootCauseLayer
		prev.Title = rec.Title
		prev.RootCauseSummary = rec.RootCauseSummary
		prev.SuggestedAction = rec.SuggestedAction
		if rec.NodeID != "" {
			prev.NodeID = rec.NodeID
		}
		if rec.RunID != "" {
			prev.RunID = rec.RunID
		}
		if rec.WorkItemID != "" {
			prev.WorkItemID = rec.WorkItemID
		}
		prev.Confidence = rec.Confidence
		prev.Evidence = rec.Evidence
		prev.LastSeenAt = rec.LastSeenAt
		prev.OccurrenceCount++
		if reopened {
			prev.Status = StatusOpen
			prev.ResolvedAt = nil
		}
		m.byFP[rec.Fingerprint] = prev
		m.id2fp[prev.ID] = rec.Fingerprint
		return prev, reopened, nil
	}
	rec.Status = StatusOpen
	rec.OccurrenceCount = 1
	m.byFP[rec.Fingerprint] = rec
	m.id2fp[rec.ID] = rec.Fingerprint
	return rec, true, nil
}

func (m *MemoryStore) ResolveMissing(_ context.Context, activeFingerprints map[string]bool, now time.Time) ([]IncidentRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var resolved []IncidentRecord
	for fp, rec := range m.byFP {
		if rec.Status == StatusResolved || activeFingerprints[fp] {
			continue
		}
		t := now.UTC()
		rec.Status = StatusResolved
		rec.ResolvedAt = &t
		rec.LastSeenAt = t
		m.byFP[fp] = rec
		resolved = append(resolved, rec)
	}
	sort.Slice(resolved, func(i, j int) bool { return resolved[i].Fingerprint < resolved[j].Fingerprint })
	return resolved, nil
}

func (m *MemoryStore) MarkNotified(_ context.Context, id string, now time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	fp, ok := m.id2fp[id]
	if !ok {
		return ErrIncidentNotFound
	}
	rec := m.byFP[fp]
	t := now.UTC()
	rec.NotifiedAt = &t
	m.byFP[fp] = rec
	return nil
}

func (m *MemoryStore) List(_ context.Context, f ListFilter) ([]IncidentRecord, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]IncidentRecord, 0, len(m.byFP))
	for _, rec := range m.byFP {
		if f.Status != "" && string(rec.Status) != f.Status {
			continue
		}
		if f.Severity != "" && rec.Severity != f.Severity {
			continue
		}
		if f.RootCauseLayer != "" && string(rec.RootCauseLayer) != f.RootCauseLayer {
			continue
		}
		if f.NodeID != "" && rec.NodeID != f.NodeID {
			continue
		}
		out = append(out, rec)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].LastSeenAt.After(out[j].LastSeenAt) })
	if f.Limit > 0 && len(out) > f.Limit {
		out = out[:f.Limit]
	}
	return out, nil
}

func (m *MemoryStore) Get(_ context.Context, id string) (IncidentRecord, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	fp, ok := m.id2fp[id]
	if !ok {
		return IncidentRecord{}, ErrIncidentNotFound
	}
	return m.byFP[fp], nil
}

func (m *MemoryStore) Ack(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	fp, ok := m.id2fp[id]
	if !ok {
		return ErrIncidentNotFound
	}
	rec := m.byFP[fp]
	if rec.Status == StatusOpen {
		rec.Status = StatusAcked
		m.byFP[fp] = rec
	}
	return nil
}

func (m *MemoryStore) Resolve(_ context.Context, id string, now time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	fp, ok := m.id2fp[id]
	if !ok {
		return ErrIncidentNotFound
	}
	rec := m.byFP[fp]
	t := now.UTC()
	rec.Status = StatusResolved
	rec.ResolvedAt = &t
	m.byFP[fp] = rec
	return nil
}

// PGStore persists incidents in PostgreSQL (0083_incidents_rca.sql).
type PGStore struct {
	pool *pgxpool.Pool
}

func NewPGStore(pool *pgxpool.Pool) *PGStore {
	return &PGStore{pool: pool}
}

func (s *PGStore) UpsertOpen(ctx context.Context, rec IncidentRecord) (IncidentRecord, bool, error) {
	if rec.ID == "" {
		rec.ID = IncidentIDFor(rec.Fingerprint)
	}
	if rec.WorkspaceID == "" {
		rec.WorkspaceID = "ws_default"
	}
	evJSON, err := json.Marshal(rec.Evidence)
	if err != nil {
		evJSON = []byte("[]")
	}
	var prevStatus string
	err = s.pool.QueryRow(ctx, `SELECT status FROM system_incidents WHERE fingerprint = $1`, rec.Fingerprint).Scan(&prevStatus)
	isNew := errors.Is(err, pgx.ErrNoRows) || prevStatus == string(StatusResolved)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return IncidentRecord{}, false, err
	}

	row := s.pool.QueryRow(ctx, `
		INSERT INTO system_incidents (
			id, workspace_id, fingerprint, severity, status, root_cause_layer,
			title, root_cause_summary, suggested_action, node_id, run_id, work_item_id,
			confidence, evidence_json, occurrence_count, first_seen_at, last_seen_at
		) VALUES (
			$1, $2, $3, $4, 'open', $5,
			$6, $7, $8, $9, $10, $11,
			$12, $13, 1, $14, $15
		)
		ON CONFLICT (fingerprint) DO UPDATE SET
			severity = EXCLUDED.severity,
			status = CASE WHEN system_incidents.status = 'resolved' THEN 'open' ELSE system_incidents.status END,
			root_cause_layer = EXCLUDED.root_cause_layer,
			title = EXCLUDED.title,
			root_cause_summary = EXCLUDED.root_cause_summary,
			suggested_action = EXCLUDED.suggested_action,
			node_id = CASE WHEN EXCLUDED.node_id <> '' THEN EXCLUDED.node_id ELSE system_incidents.node_id END,
			run_id = CASE WHEN EXCLUDED.run_id <> '' THEN EXCLUDED.run_id ELSE system_incidents.run_id END,
			work_item_id = CASE WHEN EXCLUDED.work_item_id <> '' THEN EXCLUDED.work_item_id ELSE system_incidents.work_item_id END,
			confidence = EXCLUDED.confidence,
			evidence_json = EXCLUDED.evidence_json,
			occurrence_count = system_incidents.occurrence_count + 1,
			last_seen_at = EXCLUDED.last_seen_at,
			resolved_at = CASE WHEN system_incidents.status = 'resolved' THEN NULL ELSE system_incidents.resolved_at END
		RETURNING id, workspace_id, fingerprint, severity, status, root_cause_layer,
			title, root_cause_summary, suggested_action, node_id, run_id, work_item_id,
			confidence, evidence_json, occurrence_count, first_seen_at, last_seen_at, resolved_at, notified_at
	`, rec.ID, rec.WorkspaceID, rec.Fingerprint, rec.Severity, string(rec.RootCauseLayer),
		rec.Title, rec.RootCauseSummary, rec.SuggestedAction, rec.NodeID, rec.RunID, rec.WorkItemID,
		rec.Confidence, evJSON, rec.FirstSeenAt.UTC(), rec.LastSeenAt.UTC())

	saved, err := scanIncident(row)
	return saved, isNew, err
}

func (s *PGStore) ResolveMissing(ctx context.Context, activeFingerprints map[string]bool, now time.Time) ([]IncidentRecord, error) {
	fps := make([]string, 0, len(activeFingerprints))
	for fp, ok := range activeFingerprints {
		if ok {
			fps = append(fps, fp)
		}
	}
	rows, err := s.pool.Query(ctx, `
		UPDATE system_incidents
		SET status = 'resolved', resolved_at = $1, last_seen_at = $1
		WHERE status IN ('open', 'acked')
		  AND NOT (fingerprint = ANY($2))
		RETURNING id, workspace_id, fingerprint, severity, status, root_cause_layer,
			title, root_cause_summary, suggested_action, node_id, run_id, work_item_id,
			confidence, evidence_json, occurrence_count, first_seen_at, last_seen_at, resolved_at, notified_at
	`, now.UTC(), fps)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []IncidentRecord
	for rows.Next() {
		rec, err := scanIncident(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

func (s *PGStore) MarkNotified(ctx context.Context, id string, now time.Time) error {
	ct, err := s.pool.Exec(ctx, `UPDATE system_incidents SET notified_at = $2 WHERE id = $1`, id, now.UTC())
	if err != nil {
		return err
	}
	if ct.RowsAffected() == 0 {
		return ErrIncidentNotFound
	}
	return nil
}

func (s *PGStore) List(ctx context.Context, f ListFilter) ([]IncidentRecord, error) {
	var where []string
	var args []any
	addCond := func(col, val string) {
		if val == "" {
			return
		}
		args = append(args, val)
		where = append(where, fmt.Sprintf("%s = $%d", col, len(args)))
	}
	addCond("status", f.Status)
	addCond("severity", f.Severity)
	addCond("root_cause_layer", f.RootCauseLayer)
	addCond("node_id", f.NodeID)
	limit := f.Limit
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	args = append(args, limit)
	q := `SELECT id, workspace_id, fingerprint, severity, status, root_cause_layer,
		title, root_cause_summary, suggested_action, node_id, run_id, work_item_id,
		confidence, evidence_json, occurrence_count, first_seen_at, last_seen_at, resolved_at, notified_at
		FROM system_incidents`
	if len(where) > 0 {
		q += " WHERE " + strings.Join(where, " AND ")
	}
	q += fmt.Sprintf(" ORDER BY last_seen_at DESC LIMIT $%d", len(args))
	rows, err := s.pool.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]IncidentRecord, 0)
	for rows.Next() {
		rec, err := scanIncident(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

func (s *PGStore) Get(ctx context.Context, id string) (IncidentRecord, error) {
	row := s.pool.QueryRow(ctx, `
		SELECT id, workspace_id, fingerprint, severity, status, root_cause_layer,
			title, root_cause_summary, suggested_action, node_id, run_id, work_item_id,
			confidence, evidence_json, occurrence_count, first_seen_at, last_seen_at, resolved_at, notified_at
		FROM system_incidents WHERE id = $1
	`, id)
	rec, err := scanIncident(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return IncidentRecord{}, ErrIncidentNotFound
	}
	return rec, err
}

func (s *PGStore) Ack(ctx context.Context, id string) error {
	ct, err := s.pool.Exec(ctx, `UPDATE system_incidents SET status = 'acked' WHERE id = $1 AND status = 'open'`, id)
	if err != nil {
		return err
	}
	if ct.RowsAffected() == 0 {
		if _, gerr := s.Get(ctx, id); gerr != nil {
			return gerr
		}
	}
	return nil
}

func (s *PGStore) Resolve(ctx context.Context, id string, now time.Time) error {
	ct, err := s.pool.Exec(ctx, `UPDATE system_incidents SET status = 'resolved', resolved_at = $2 WHERE id = $1`, id, now.UTC())
	if err != nil {
		return err
	}
	if ct.RowsAffected() == 0 {
		return ErrIncidentNotFound
	}
	return nil
}

type scanner interface {
	Scan(dest ...any) error
}

func scanIncident(row scanner) (IncidentRecord, error) {
	var rec IncidentRecord
	var status, layer string
	var evRaw []byte
	err := row.Scan(
		&rec.ID, &rec.WorkspaceID, &rec.Fingerprint, &rec.Severity, &status, &layer,
		&rec.Title, &rec.RootCauseSummary, &rec.SuggestedAction, &rec.NodeID, &rec.RunID, &rec.WorkItemID,
		&rec.Confidence, &evRaw, &rec.OccurrenceCount, &rec.FirstSeenAt, &rec.LastSeenAt, &rec.ResolvedAt, &rec.NotifiedAt,
	)
	if err != nil {
		return IncidentRecord{}, err
	}
	rec.Status = IncidentStatus(status)
	rec.RootCauseLayer = RootCauseLayer(layer)
	if len(evRaw) > 0 {
		_ = json.Unmarshal(evRaw, &rec.Evidence)
	}
	return rec, nil
}
