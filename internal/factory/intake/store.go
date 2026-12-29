package intake

import (
	"context"
	"encoding/json"
	"errors"
	"log"

	"github.com/jackc/pgx/v5"

	"github.com/aegis/aegis/internal/factory/blueprint"
	"github.com/aegis/aegis/internal/factory/definition"
	"github.com/aegis/aegis/internal/factory/publish"
	"github.com/aegis/aegis/internal/factory/workitem"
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
		var branch string
		f.Repo, branch, f.Sources = read(files)
		if f.Sources == (Sources{}) || f.Repo == "" {
			continue
		}
		if f.Branch = branch; branch == "" {
			log.Printf("intake: %s looks for work but does not publish it", f.ID)
			continue
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

// Newest implements Store.
func (s PostgresStore) Newest(ctx context.Context, factoryID, origin string) (*Item, error) {
	return newest(ctx, s.Pool, factoryID, origin)
}

func newest(ctx context.Context, q interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}, factoryID, origin string) (*Item, error) {
	var it Item
	err := q.QueryRow(ctx, `SELECT state, created_at FROM work_items WHERE factory_id = $1 AND source_ref->>'origin' = $2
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

func read(files []definition.File) (repo, branch string, sources Sources) {
	tree, _ := definition.Parse(files)
	if tree == nil || len(tree.Factory.Repositories) == 0 {
		return "", "", Sources{}
	}
	r := tree.Factory.Repositories[0]
	return r.Owner + "/" + r.Name, publish.BaseOf(tree), ParseSources(tree)
}

// OfSnapshot returns the factory of a definition, and the stages where work on
// a finding may start: those whose result the harness checks.
func OfSnapshot(snap definition.Snapshot) (Factory, []string) {
	f := Factory{ID: snap.FactoryID, WorkspaceID: snap.WorkspaceID}
	f.Repo, f.Branch, f.Sources = read(snap.Files)
	var stages []string
	if c, err := blueprint.Compile(snap); err == nil {
		for name, st := range c.Stages {
			if workitem.BuildVerifyContext(st, workitem.WorkItem{}) != nil {
				stages = append(stages, name)
			}
		}
	}
	return f, stages
}
