package maintenance

import (
	"context"
	"database/sql"
	"time"
)

// PruneCandidates returns ids of records below the confidence floor that
// have not been recalled within unusedFor. These are safe to prune.
func PruneCandidates(ctx context.Context, db *sql.DB, floor float64, unusedFor time.Duration) ([]int64, error) {
	cutoff := time.Now().Add(-unusedFor)
	rows, err := db.QueryContext(ctx,
		`SELECT id FROM knowledge_records
		 WHERE confidence < $1 AND (last_recalled_at IS NULL OR last_recalled_at < $2)
		 ORDER BY confidence ASC LIMIT 1000`, floor, cutoff)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// StaleEntries returns ids of records not recalled within unusedFor,
// regardless of confidence. Used for review, not automatic deletion.
func StaleEntries(ctx context.Context, db *sql.DB, unusedFor time.Duration) ([]int64, error) {
	cutoff := time.Now().Add(-unusedFor)
	rows, err := db.QueryContext(ctx,
		`SELECT id FROM knowledge_records
		 WHERE last_recalled_at IS NULL OR last_recalled_at < $1
		 ORDER BY last_recalled_at ASC NULLS FIRST LIMIT 1000`, cutoff)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// PromotionCandidates returns ids of high-confidence, frequently-recalled
// records that are candidates for promotion to a higher tier (e.g. a
// shared teamwiki).
func PromotionCandidates(ctx context.Context, db *sql.DB) ([]int64, error) {
	rows, err := db.QueryContext(ctx,
		`SELECT id FROM knowledge_records
		 WHERE confidence >= 0.8 AND recalled_count >= 3
		 ORDER BY confidence DESC LIMIT 1000`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}
