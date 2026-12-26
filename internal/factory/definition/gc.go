package definition

import (
	"context"
	"fmt"
	"time"
)

// SnapshotGCCandidate describes one immutable definition snapshot eligible for
// retention pruning / archival (not active, not referenced by non-terminal work
// items or evaluation records, older than threshold, outside newest N kept).
type SnapshotGCCandidate struct {
	ID          string    `json:"id"`
	FactoryID   string    `json:"factory_id"`
	WorkspaceID string    `json:"workspace_id"`
	Seq         int64     `json:"seq"`
	CreatedAt   time.Time `json:"created_at"`
}

// SnapshotGCResult summarizes a dry-run or attempted retention pass.
type SnapshotGCResult struct {
	KeepPerFactory int                   `json:"keep_per_factory"`
	OlderThanDays  int                   `json:"older_than_days"`
	DryRun         bool                  `json:"dry_run"`
	Candidates     []SnapshotGCCandidate `json:"candidates"`
	DeletedCount   int64                 `json:"deleted_count"`
	Note           string                `json:"note,omitempty"`
}

// PlanSnapshotGC finds immutable factory_definitions rows that are safe to
// archive/prune. It never touches active factory pointers or snapshots still
// referenced by work_items or benchmark/scorer tables.
func (s *PostgresStore) PlanSnapshotGC(ctx context.Context, keepPerFactory int, olderThan time.Duration) ([]SnapshotGCCandidate, error) {
	if keepPerFactory < 1 {
		keepPerFactory = 10
	}
	if olderThan <= 0 {
		olderThan = 30 * 24 * time.Hour
	}
	cutoff := time.Now().UTC().Add(-olderThan)
	rows, err := s.pool.Query(ctx, `
		WITH ranked AS (
			SELECT d.id, d.factory_id, d.workspace_id, d.seq, d.created_at,
			       ROW_NUMBER() OVER (PARTITION BY d.factory_id ORDER BY d.seq DESC) AS rn
			  FROM factory_definitions d
		)
		SELECT r.id, r.factory_id, r.workspace_id, r.seq, r.created_at
		  FROM ranked r
		 WHERE r.rn > $1
		   AND r.created_at < $2
		   AND NOT EXISTS (
		       SELECT 1 FROM factories f WHERE f.definition_id = r.id
		   )
		   AND NOT EXISTS (
		       SELECT 1 FROM work_items wi
		        WHERE wi.definition_snapshot_id = r.id
		          AND wi.state NOT IN ('completed','failed','cancelled','done')
		   )
		   AND NOT EXISTS (
		       SELECT 1 FROM scorer_results sr WHERE sr.definition_snapshot_id = r.id
		   )
		   AND NOT EXISTS (
		       SELECT 1 FROM benchmark_runs br WHERE br.definition_snapshot_id = r.id
		   )
		 ORDER BY r.factory_id, r.seq ASC`, keepPerFactory, cutoff)
	if err != nil {
		return nil, fmt.Errorf("definition/gc: plan: %w", err)
	}
	defer rows.Close()
	out := make([]SnapshotGCCandidate, 0)
	for rows.Next() {
		var c SnapshotGCCandidate
		if err := rows.Scan(&c.ID, &c.FactoryID, &c.WorkspaceID, &c.Seq, &c.CreatedAt); err != nil {
			return nil, fmt.Errorf("definition/gc: scan: %w", err)
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// PruneSnapshots runs PlanSnapshotGC and, when dryRun is false, attempts to
// remove eligible rows. Because 0016 protects factory_definitions with an
// immutability trigger, deletion succeeds only on databases where the operator
// explicitly ran an archival maintenance unlock; otherwise it returns the plan
// plus an actionable note without mutating data.
func (s *PostgresStore) PruneSnapshots(ctx context.Context, keepPerFactory int, olderThan time.Duration, dryRun bool) (SnapshotGCResult, error) {
	if keepPerFactory < 1 {
		keepPerFactory = 10
	}
	if olderThan <= 0 {
		olderThan = 30 * 24 * time.Hour
	}
	cands, err := s.PlanSnapshotGC(ctx, keepPerFactory, olderThan)
	if err != nil {
		return SnapshotGCResult{}, err
	}
	res := SnapshotGCResult{
		KeepPerFactory: keepPerFactory,
		OlderThanDays:  int(olderThan / (24 * time.Hour)),
		DryRun:         dryRun,
		Candidates:     cands,
	}
	if dryRun || len(cands) == 0 {
		return res, nil
	}
	ids := make([]string, len(cands))
	for i, c := range cands {
		ids[i] = c.ID
	}
	tag, err := s.pool.Exec(ctx, `DELETE FROM factory_definitions WHERE id = ANY($1)`, ids)
	if err != nil {
		res.Note = "immutable trigger blocked direct DELETE (archive rows or unlock trigger during maintenance window): " + err.Error()
		return res, nil
	}
	res.DeletedCount = tag.RowsAffected()
	return res, nil
}
