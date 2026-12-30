package decisions

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/aegis/aegis/internal/factory/workitem"
)

// PostgresStore keeps the log in decision_log.
type PostgresStore struct{ Pool *pgxpool.Pool }

// inTx joins the transaction of a work item, behind a savepoint: the log must
// never undo the event that it writes down.
func (s *PostgresStore) inTx(ctx context.Context, fn func(pgx.Tx) error) error {
	if tx, ok := workitem.TxFromContext(ctx); ok {
		return pgx.BeginFunc(ctx, tx, fn)
	}
	return pgx.BeginFunc(ctx, s.Pool, fn)
}

// Add appends an entry and returns its id, or 0 if its event is there already.
func (s *PostgresStore) Add(ctx context.Context, e Entry) (id int64, err error) {
	if e = e.cleaned(); e.Decision == "" {
		return 0, ErrEmpty
	}
	err = s.inTx(ctx, func(tx pgx.Tx) error {
		var about *int64
		if e.About != 0 || e.AboutKey != "" {
			// Entries that belong together all name the first one.
			var factory, item string
			err := tx.QueryRow(ctx, `SELECT COALESCE(about, id), factory_id, work_item_id FROM decision_log
				WHERE workspace_id = $1 AND (id = $2 OR dedupe_key = NULLIF($3, ''))`, e.WorkspaceID, e.About, e.AboutKey).Scan(&about, &factory, &item)
			if errors.Is(err, pgx.ErrNoRows) && e.About != 0 {
				return ErrAboutNotFound
			} else if err != nil && !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
			if e.FactoryID == "" {
				e.FactoryID = factory
			}
			if e.WorkItemID == "" {
				e.WorkItemID = item
			}
		}
		err := tx.QueryRow(ctx, `
			INSERT INTO decision_log (workspace_id, factory_id, work_item_id, about, decision, reasoning, context, outcome, made_by_kind, made_by, link, dedupe_key)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,NULLIF($12, '')) ON CONFLICT (workspace_id, dedupe_key) DO NOTHING RETURNING id`,
			e.WorkspaceID, e.FactoryID, e.WorkItemID, about, e.Decision, e.Reasoning, e.Context, e.Outcome, e.MadeByKind, e.MadeBy, e.Link, e.Key).Scan(&id)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		return err
	})
	return id, err
}

// Filter narrows a list. Empty fields do not.
type Filter struct {
	FactoryID  string
	WorkItemID string
	MadeByKind string
	Text       string // every word must occur
	Before     int64  // the page after the thread with this id
	Limit      int
}

const columns = `id, workspace_id, factory_id, work_item_id, COALESCE(about, 0), decision, reasoning, context, outcome, made_by_kind, made_by, link, created_at`

// buildDecisionListQuery builds the explicit firsts subquery for List so PG 18+
// never caches a generic plan over optional ($n = '' OR col = $n) predicates
// and omits the unnest/concat_ws text-search SubPlan when Text is empty.
// Placeholders start at $2 because threads() prepends workspace_id as $1.
func buildDecisionListQuery(f Filter) (string, []any) {
	if f.Limit < 1 || f.Limit > 100 {
		f.Limit = 50
	}
	var b strings.Builder
	b.WriteString(`SELECT DISTINCT COALESCE(about, id) AS first FROM decision_log WHERE workspace_id = $1`)
	args := make([]any, 0, 6)
	nextArg := func(v any) int {
		args = append(args, v)
		return len(args) + 1 // $1 is workspace_id
	}
	if f.FactoryID != "" {
		fmt.Fprintf(&b, ` AND factory_id = $%d`, nextArg(f.FactoryID))
	}
	if f.WorkItemID != "" {
		fmt.Fprintf(&b, ` AND work_item_id = $%d`, nextArg(f.WorkItemID))
	}
	if f.MadeByKind != "" {
		fmt.Fprintf(&b, ` AND made_by_kind = $%d`, nextArg(f.MadeByKind))
	}
	if f.Before != 0 {
		fmt.Fprintf(&b, ` AND COALESCE(about, id) < $%d`, nextArg(f.Before))
	}
	if words := strings.Fields(f.Text); len(words) > 0 {
		fmt.Fprintf(&b, ` AND NOT EXISTS (SELECT 1 FROM unnest($%d::text[]) w
				WHERE strpos(lower(concat_ws(' ', decision, reasoning, context, outcome, made_by)), lower(w)) = 0)`, nextArg(words))
	}
	fmt.Fprintf(&b, ` ORDER BY first DESC LIMIT $%d`, nextArg(f.Limit+1))
	return b.String(), args
}

// List returns threads with an entry that matches, the newest first, and
// whether there are more.
func (s *PostgresStore) List(ctx context.Context, workspaceID string, f Filter) ([]Thread, bool, error) {
	if f.Limit < 1 || f.Limit > 100 {
		f.Limit = 50
	}
	firsts, args := buildDecisionListQuery(f)
	out, err := s.threads(ctx, workspaceID, firsts, args...)
	if err != nil {
		return nil, false, err
	}
	if len(out) > f.Limit {
		return out[:f.Limit], true, nil
	}
	return out, false, nil
}

// threads reads the threads whose first ids the query selects. $1 is the workspace.
func (s *PostgresStore) threads(ctx context.Context, workspaceID, firsts string, args ...any) ([]Thread, error) {
	var all []Entry
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `WITH firsts AS (`+firsts+`) SELECT `+columns+` FROM decision_log
			WHERE workspace_id = $1 AND (id IN (SELECT * FROM firsts) OR about IN (SELECT * FROM firsts)) ORDER BY id`,
			append([]any{workspaceID}, args...)...)
		if err != nil {
			return err
		}
		all, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (e Entry, err error) {
			err = row.Scan(&e.ID, &e.WorkspaceID, &e.FactoryID, &e.WorkItemID, &e.About, &e.Decision, &e.Reasoning, &e.Context, &e.Outcome,
				&e.MadeByKind, &e.MadeBy, &e.Link, &e.CreatedAt)
			return e, err
		})
		return err
	})
	if err != nil {
		return nil, err
	}
	out, at := []Thread{}, map[int64]int{}
	for _, e := range all {
		if e.About == 0 {
			at[e.ID] = len(out)
			out = append(out, Thread{Entry: e, Later: []Entry{}})
		} else if i, ok := at[e.About]; ok {
			out[i].Later = append(out[i].Later, e)
		}
	}
	slices.Reverse(out)
	return out, nil
}

// ForRun returns what was decided before that fits a task, fenced for the
// prompt, or "". What was decided about the work item itself is left out: its
// agents are told that already.
func (s *PostgresStore) ForRun(ctx context.Context, workspaceID, factoryID, workItemID, task string) (string, error) {
	// Lessons reach agents on their own way, which leaves some work items
	// without them to compare. The log must not tell those the same.
	const some = `(SELECT id FROM decision_log WHERE workspace_id = $1 AND about IS NULL AND work_item_id IS DISTINCT FROM NULLIF($3, '')
		AND COALESCE(dedupe_key, '') NOT LIKE 'lesson:%' AND factory_id `
	all, err := s.threads(ctx, workspaceID, some+`= $2 ORDER BY id DESC LIMIT 300) UNION ALL `+some+`<> $2 ORDER BY id DESC LIMIT 200)`,
		factoryID, workItemID)
	if err != nil {
		return "", err
	}
	return prompt(pick(all, factoryID, words(task)), factoryID), nil
}

// OfBenchmark says whether a budget task belongs to a benchmark, whose agents
// must not read how a problem was solved.
func (s *PostgresStore) OfBenchmark(ctx context.Context, taskID string) (yes bool, err error) {
	err = s.Pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM work_items WHERE budget_task_id = $1 AND source = 'benchmark')`, taskID).Scan(&yes)
	return yes, err
}
