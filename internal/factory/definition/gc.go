package definition

import (
	"context"
	"fmt"
	"time"
)

// SnapshotGCCandidate describes one definition snapshot that nothing live uses:
// it is old, not among the newest of its factory, and not referenced by the
// factory, an automation, an unfinished work item or an evaluation record.
type SnapshotGCCandidate struct {
	ID          string    `json:"id"`
	FactoryID   string    `json:"factory_id"`
	WorkspaceID string    `json:"workspace_id"`
	Seq         int64     `json:"seq"`
	AppliedAt   time.Time `json:"applied_at"`
}

// PlanSnapshotGC lists the snapshots that nothing live uses any more. It only
// reports: factory_definitions is immutable (R16), and each snapshot is also the
// parent of the next one, so none of them can be deleted.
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
			SELECT d.id, d.factory_id, d.workspace_id, d.seq, d.applied_at,
			       ROW_NUMBER() OVER (PARTITION BY d.factory_id ORDER BY d.seq DESC) AS rn
			  FROM factory_definitions d
		)
		SELECT r.id, r.factory_id, r.workspace_id, r.seq, r.applied_at
		  FROM ranked r
		 WHERE r.rn > $1
		   AND r.applied_at < $2
		   AND NOT EXISTS (
		       SELECT 1 FROM factories f WHERE f.definition_id = r.id
		   )
		   AND NOT EXISTS (
		       SELECT 1 FROM automations a WHERE a.definition_snapshot_id = r.id
		   )
		   AND NOT EXISTS (
		       SELECT 1 FROM work_items wi
		        WHERE wi.definition_snapshot_id = r.id
		          AND wi.state NOT IN ('done','failed','cancelled')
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
		if err := rows.Scan(&c.ID, &c.FactoryID, &c.WorkspaceID, &c.Seq, &c.AppliedAt); err != nil {
			return nil, fmt.Errorf("definition/gc: scan: %w", err)
		}
		out = append(out, c)
	}
	return out, rows.Err()
}
