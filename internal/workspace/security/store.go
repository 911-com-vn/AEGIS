package security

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

// MemoryStore is the deterministic in-memory implementation of Store.
type MemoryStore struct {
	mu       sync.Mutex
	scans    map[string]Scan
	findings map[string]Finding
	now      func() time.Time
}

func NewMemoryStore() *MemoryStore {
	return &MemoryStore{scans: map[string]Scan{}, findings: map[string]Finding{}, now: time.Now}
}

func (s *MemoryStore) clock() time.Time {
	if s.now != nil {
		return s.now().UTC()
	}
	return time.Now().UTC()
}

func (s *MemoryStore) CreateScan(_ context.Context, sc Scan) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.scans[sc.ID]; ok {
		return ErrInvalidInput
	}
	if sc.CreatedAt.IsZero() {
		sc.CreatedAt = s.clock()
	}
	if sc.Counts == nil {
		sc.Counts = map[string]int{}
	}
	s.scans[sc.ID] = sc
	return nil
}

func (s *MemoryStore) GetScan(_ context.Context, ws, id string) (Scan, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sc, ok := s.scans[id]
	if !ok || sc.WorkspaceID != ws {
		return Scan{}, ErrNotFound
	}
	return sc, nil
}

func (s *MemoryStore) UpdateScan(_ context.Context, sc Scan) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.scans[sc.ID]; !ok {
		return ErrNotFound
	}
	s.scans[sc.ID] = sc
	return nil
}

func (s *MemoryStore) CreateFindings(_ context.Context, findings []Finding) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, f := range findings {
		if f.ID == "" {
			return ErrInvalidInput
		}
		if f.UpdatedAt.IsZero() {
			f.UpdatedAt = s.clock()
		}
		if f.Status == "" {
			f.Status = "open"
		}
		s.findings[f.ID] = f
	}
	return nil
}

func (s *MemoryStore) GetFinding(_ context.Context, ws, id string) (Finding, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, ok := s.findings[id]
	if !ok || f.WorkspaceID != ws {
		return Finding{}, ErrNotFound
	}
	return f, nil
}

func (s *MemoryStore) ListFindings(_ context.Context, ws, scanID, status string) ([]Finding, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []Finding{}
	for _, f := range s.findings {
		if f.WorkspaceID == ws && (scanID == "" || f.ScanID == scanID) && (status == "" || f.Status == status) {
			out = append(out, f)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Severity != out[j].Severity {
			return severityRank(out[i].Severity) < severityRank(out[j].Severity)
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

func severityRank(s string) int {
	switch s {
	case "critical":
		return 0
	case "high":
		return 1
	case "medium":
		return 2
	case "low":
		return 3
	default:
		return 4
	}
}

func (s *MemoryStore) UpdateFinding(_ context.Context, f Finding) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.findings[f.ID]; !ok {
		return ErrNotFound
	}
	if f.UpdatedAt.IsZero() {
		f.UpdatedAt = s.clock()
	}
	s.findings[f.ID] = f
	return nil
}

// ---- PostgresStore --------------------------------------------------------

type PostgresStore struct{ pool *pgxpool.Pool }

func NewPostgresStore(pool *pgxpool.Pool) *PostgresStore { return &PostgresStore{pool: pool} }

const (
	selectScanCols = `id, workspace_id, COALESCE(factory_id,''), COALESCE(run_id,''),
		status, profile, counts, started_by, created_at, completed_at`
	selectFindingCols = `id, scan_id, workspace_id, severity, rule_id, title, description,
		COALESCE(file_path,''), COALESCE(line_no,0), status, COALESCE(fix_work_item_id,''),
		COALESCE(ignore_reason,''), COALESCE(updated_by,''), updated_at`
)

func scanScan(row interface{ Scan(...any) error }) (Scan, error) {
	var sc Scan
	var counts []byte
	err := row.Scan(&sc.ID, &sc.WorkspaceID, &sc.FactoryID, &sc.RunID, &sc.Status,
		&sc.Profile, &counts, &sc.StartedBy, &sc.CreatedAt, &sc.CompletedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Scan{}, ErrNotFound
	}
	if err == nil {
		sc.Counts = map[string]int{}
		_ = json.Unmarshal(counts, &sc.Counts)
	}
	return sc, err
}

func scanFinding(row interface{ Scan(...any) error }) (Finding, error) {
	var f Finding
	err := row.Scan(&f.ID, &f.ScanID, &f.WorkspaceID, &f.Severity, &f.RuleID,
		&f.Title, &f.Description, &f.FilePath, &f.LineNo, &f.Status,
		&f.FixWorkItemID, &f.IgnoreReason, &f.UpdatedBy, &f.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Finding{}, ErrNotFound
	}
	return f, err
}

func jsonOrEmpty(v map[string]int) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		return []byte("{}")
	}
	return b
}

func (s *PostgresStore) CreateScan(ctx context.Context, sc Scan) error {
	_, err := s.pool.Exec(ctx, `INSERT INTO workspace_security_scans
		(id, workspace_id, factory_id, run_id, status, profile, counts, started_by, created_at, completed_at)
		VALUES ($1,$2,NULLIF($3,''),NULLIF($4,''),$5,$6,$7,$8,$9,$10)`,
		sc.ID, sc.WorkspaceID, sc.FactoryID, sc.RunID, sc.Status, sc.Profile,
		jsonOrEmpty(sc.Counts), sc.StartedBy, sc.CreatedAt, sc.CompletedAt)
	return err
}

func (s *PostgresStore) GetScan(ctx context.Context, ws, id string) (Scan, error) {
	return scanScan(s.pool.QueryRow(ctx, `SELECT `+selectScanCols+
		` FROM workspace_security_scans WHERE workspace_id=$1 AND id=$2`, ws, id))
}

func (s *PostgresStore) UpdateScan(ctx context.Context, sc Scan) error {
	tag, err := s.pool.Exec(ctx, `UPDATE workspace_security_scans
		SET status=$3, counts=$4, completed_at=$5 WHERE workspace_id=$1 AND id=$2`,
		sc.WorkspaceID, sc.ID, sc.Status, jsonOrEmpty(sc.Counts), sc.CompletedAt)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return err
}

func (s *PostgresStore) CreateFindings(ctx context.Context, findings []Finding) error {
	if len(findings) == 0 {
		return nil
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	b := &pgx.Batch{}
	for _, f := range findings {
		b.Queue(`INSERT INTO security_findings
			(id, scan_id, workspace_id, severity, rule_id, title, description, file_path,
			 line_no, status, fix_work_item_id, ignore_reason, updated_by, updated_at)
			VALUES ($1,$2,$3,$4,$5,$6,$7,NULLIF($8,''),NULLIF($9,0),$10,
			        NULLIF($11,''),NULLIF($12,''),NULLIF($13,''),$14)`,
			f.ID, f.ScanID, f.WorkspaceID, f.Severity, f.RuleID, f.Title, f.Description,
			f.FilePath, f.LineNo, f.Status, f.FixWorkItemID, f.IgnoreReason, f.UpdatedBy, f.UpdatedAt)
	}
	br := tx.SendBatch(ctx, b)
	for i := 0; i < b.Len(); i++ {
		if _, err := br.Exec(); err != nil {
			_ = br.Close()
			return err
		}
	}
	if err := br.Close(); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s *PostgresStore) GetFinding(ctx context.Context, ws, id string) (Finding, error) {
	return scanFinding(s.pool.QueryRow(ctx, `SELECT `+selectFindingCols+
		` FROM security_findings WHERE workspace_id=$1 AND id=$2`, ws, id))
}

func buildListFindingsQuery(ws, scanID, status string) (string, []any) {
	var b strings.Builder
	b.WriteString(`SELECT ` + selectFindingCols + ` FROM security_findings WHERE workspace_id=$1`)
	args := []any{ws}
	if scanID != "" {
		args = append(args, scanID)
		fmt.Fprintf(&b, ` AND scan_id=$%d`, len(args))
	}
	if status != "" {
		args = append(args, status)
		fmt.Fprintf(&b, ` AND status=$%d`, len(args))
	}
	b.WriteString(` ORDER BY CASE severity WHEN 'critical' THEN 0 WHEN 'high' THEN 1 WHEN 'medium' THEN 2 ELSE 3 END, id`)
	return b.String(), args
}

func (s *PostgresStore) ListFindings(ctx context.Context, ws, scanID, status string) ([]Finding, error) {
	q, args := buildListFindingsQuery(ws, scanID, status)
	rows, err := s.pool.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Finding{}
	for rows.Next() {
		f, e := scanFinding(rows)
		if e != nil {
			return nil, e
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

func (s *PostgresStore) UpdateFinding(ctx context.Context, f Finding) error {
	tag, err := s.pool.Exec(ctx, `UPDATE security_findings
		SET status=$3, fix_work_item_id=NULLIF($4,''), ignore_reason=NULLIF($5,''),
		    updated_by=NULLIF($6,''), updated_at=$7 WHERE workspace_id=$1 AND id=$2`,
		f.WorkspaceID, f.ID, f.Status, f.FixWorkItemID, f.IgnoreReason, f.UpdatedBy, f.UpdatedAt)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return err
}
