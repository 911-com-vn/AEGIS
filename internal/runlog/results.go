package runlog

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	MaxResultBytes = 8 << 20
	MaxRunBytes    = 200 << 20
)

var (
	ErrNotFound  = errors.New("result not found")
	ErrTooLarge  = errors.New("it is over the limit of 8 MB for one result")
	ErrQuotaFull = errors.New("the results kept for this run are at their limit of 200 MB")
)

// Results keeps whole tool results.
type Results struct{ Pool *pgxpool.Pool }

// Result is a tool result and who made it. RunID is empty for a caller that
// was not in a run.
type Result struct {
	WorkspaceID, RunID, PrincipalID, Tool, Content string
}

// Save keeps a result and returns its ID. The same call with the same answer
// has the same ID. A different answer gets another one, so that pages of the
// first are never mixed with it.
func (s *Results) Save(ctx context.Context, r Result, args []byte) (string, error) {
	if len(r.Content) > MaxResultBytes {
		return "", ErrTooLarge
	}
	h := sha256.New()
	for _, part := range []string{r.WorkspaceID, r.RunID, r.PrincipalID, r.Tool, string(args), r.Content} {
		sum := sha256.Sum256([]byte(part))
		h.Write(sum[:])
	}
	id := "res_" + hex.EncodeToString(h.Sum(nil))[:32]
	owner := r.RunID
	if owner == "" {
		owner = r.PrincipalID
	}
	return id, pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		// Two calls at once must not both take the last of the space.
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('tool_results:' || $1, 0))`, owner); err != nil {
			return err
		}
		var used int64
		if err := tx.QueryRow(ctx, `SELECT COALESCE(SUM(octet_length(content)), 0) FROM tool_results
			WHERE run_id = $1 AND ($1 <> '' OR principal_id = $2) AND id <> $3`, r.RunID, r.PrincipalID, id).Scan(&used); err != nil {
			return err
		}
		if used+int64(len(r.Content)) > MaxRunBytes {
			return ErrQuotaFull
		}
		_, err := tx.Exec(ctx, `INSERT INTO tool_results (id, workspace_id, run_id, principal_id, tool, content)
			VALUES ($1, $2, $3, $4, $5, $6) ON CONFLICT (id) DO UPDATE SET created_at = NOW()`,
			id, r.WorkspaceID, r.RunID, r.PrincipalID, r.Tool, []byte(r.Content))
		return err
	})
}

// Load returns a result made in one of the runs or, without runs, one that the
// principal made outside of any run. Others look unknown.
func (s *Results) Load(ctx context.Context, id string, workspaces, runs []string, principalID string) (string, error) {
	if !strings.HasPrefix(id, "res_") || len(id) > 64 {
		return "", ErrNotFound
	}
	var content []byte
	err := s.Pool.QueryRow(ctx, `SELECT content FROM tool_results WHERE id = $1 AND workspace_id = ANY($2)
		AND CASE WHEN cardinality($3::text[]) > 0 THEN run_id <> '' AND run_id = ANY($3) ELSE run_id = '' AND principal_id = $4 END`,
		id, append([]string{}, workspaces...), append([]string{}, runs...), principalID).Scan(&content)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrNotFound
	}
	return string(content), err
}
