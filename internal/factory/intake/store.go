package intake

import (
	"context"
	"encoding/json"
	"errors"
	"log"

	"github.com/jackc/pgx/v5"

	"github.com/aegis/aegis/internal/factory/definition"
	"github.com/aegis/aegis/internal/factory/publish"
)

// PostgresStore reads factories and work items.
type PostgresStore struct{ *publish.PostgresStore }

// Factories lists the factories that are not paused and name a source of work.
func (s PostgresStore) Factories(ctx context.Context) ([]Factory, error) {
	rows, err := s.Pool.Query(ctx, `
		SELECT f.id, f.workspace_id, d.files FROM factories f JOIN factory_definitions d ON d.id = f.definition_id
		WHERE NOT f.paused AND d.files::text LIKE '%sources:%'`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Factory
	for rows.Next() {
		var f Factory
		var raw []byte
		if err := rows.Scan(&f.ID, &f.WorkspaceID, &raw); err != nil {
			return nil, err
		}
		var files []definition.File
		if err := json.Unmarshal(raw, &files); err != nil {
			return nil, err
		}
		tree, _ := definition.Parse(files)
		if f.Sources = ParseSources(tree); f.Sources == (Sources{}) || len(tree.Factory.Repositories) == 0 {
			continue
		}
		f.Repo = tree.Factory.Repositories[0].Owner + "/" + tree.Factory.Repositories[0].Name
		if f.Branch = publish.BaseOf(tree); f.Branch == "" {
			log.Printf("intake: %s looks for work but does not publish it", f.ID)
			continue
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

// Newest implements Store.
func (s PostgresStore) Newest(ctx context.Context, factoryID, origin string) (*Item, error) {
	var it Item
	err := s.Pool.QueryRow(ctx, `SELECT state, created_at FROM work_items WHERE factory_id = $1 AND source_ref->>'origin' = $2
		ORDER BY created_at DESC LIMIT 1`, factoryID, origin).Scan(&it.State, &it.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return &it, err
}

// Active implements Store.
func (s PostgresStore) Active(ctx context.Context, factoryID string) (int, error) {
	var n int
	err := s.Pool.QueryRow(ctx, `SELECT count(*) FROM work_items WHERE factory_id = $1 AND state IN ('queued', 'running')`, factoryID).Scan(&n)
	return n, err
}
