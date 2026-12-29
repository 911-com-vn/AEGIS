package publish

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/aegis/aegis/internal/factory/definition"
	"github.com/aegis/aegis/internal/factory/integration"
	"github.com/aegis/aegis/internal/factory/workitem"
)

// States of a publication.
const (
	StatePending  = "pending"  // has to be pushed
	StateOpen     = "open"     // the pull request waits for a person
	StateRevising = "revising" // back at the agent
	StateMerged   = "merged"
	StateClosed   = "closed"
	StateFailed   = "failed"
)

// Row is one publication (factory_publications).
type Row struct {
	WorkItemID  string                     `json:"work_item_id"`
	WorkspaceID string                     `json:"workspace_id"`
	FactoryID   string                     `json:"factory_id"`
	Repo        string                     `json:"repo"`
	Base        string                     `json:"base_branch"`
	Branch      string                     `json:"branch"`
	Stage       string                     `json:"stage"`
	RunID       string                     `json:"run_id"`
	BaseSHA     string                     `json:"base_sha"`
	CommitSHA   string                     `json:"commit_sha"`
	TreeSHA     string                     `json:"tree_sha"`
	Card        integration.PREvidenceCard `json:"card"`
	Forbidden   []string                   `json:"-"`
	State       string                     `json:"state"`
	Attempts    int                        `json:"attempts"`
	LastError   string                     `json:"last_error,omitempty"`
	HeadSHA     string                     `json:"head_sha,omitempty"`
	PRNumber    int                        `json:"pr_number,omitempty"`
	PRURL       string                     `json:"pr_url,omitempty"`
	MergeSHA    string                     `json:"merge_sha,omitempty"`
	CIState     string                     `json:"ci_state,omitempty"`
	Revisions   int                        `json:"revisions"`
	Closes      int                        `json:"closes,omitempty"`
	Files       []string                   `json:"files"`
	// ClosedReason is what the person said who closed the pull request.
	ClosedReason string `json:"closed_reason,omitempty"`
	// Aftermath says what happened in the day after the merge.
	Aftermath    string     `json:"aftermath,omitempty"`
	EndedAt      *time.Time `json:"ended_at,omitempty"`
	SeenReviewID int64      `json:"-"`
	// ChangedByPerson: a person added commits of their own before the merge.
	ChangedByPerson bool      `json:"changed_by_person,omitempty"`
	CreatedAt       time.Time `json:"created_at"`
	UpdatedAt       time.Time `json:"updated_at"`
}

// Settings say who may work with a factory from GitHub, and what it may use.
type Settings struct {
	Assigners     []string `json:"assigners"`
	Reviewers     []string `json:"reviewers"`
	DailyLimitUSD float64  `json:"daily_limit_usd"`
	MaxOpenPRs    int      `json:"max_open_prs"`
	// Acceptance is nil in SaveSettings when it stays as it is.
	Acceptance *Acceptance `json:"acceptance,omitempty"`
}

// PostgresStore keeps publications and settings.
type PostgresStore struct {
	Pool *pgxpool.Pool
	// Deciding is held around a decision on a proposal. The work item that it
	// creates needs a second connection, which others that wait for the lock in
	// the database could otherwise all be holding.
	Deciding sync.Mutex
}

const columns = `work_item_id, workspace_id, factory_id, repo, base_branch, branch, stage, run_id, base_sha, commit_sha, tree_sha,
	card, forbidden, state, attempts, last_error, head_sha, pr_number, pr_url, merge_sha, ci_state, revisions, seen_review_id, closes, files, closed_reason, aftermath, ended_at, created_at, updated_at, changed_by_person`

func scan(row pgx.Row) (Row, error) {
	var r Row
	var card, forbidden, files []byte
	err := row.Scan(&r.WorkItemID, &r.WorkspaceID, &r.FactoryID, &r.Repo, &r.Base, &r.Branch, &r.Stage, &r.RunID, &r.BaseSHA, &r.CommitSHA, &r.TreeSHA,
		&card, &forbidden, &r.State, &r.Attempts, &r.LastError, &r.HeadSHA, &r.PRNumber, &r.PRURL, &r.MergeSHA, &r.CIState, &r.Revisions, &r.SeenReviewID, &r.Closes, &files, &r.ClosedReason, &r.Aftermath, &r.EndedAt, &r.CreatedAt, &r.UpdatedAt, &r.ChangedByPerson)
	if err != nil {
		return Row{}, err
	}
	return r, errors.Join(json.Unmarshal(card, &r.Card), json.Unmarshal(forbidden, &r.Forbidden), json.Unmarshal(files, &r.Files))
}

// Request queues a change. It joins the transaction of the work item, and for a
// revision it keeps the pull request that already exists.
func (s *PostgresStore) Request(ctx context.Context, r Row) error {
	card, err := json.Marshal(r.Card)
	if err != nil {
		return err
	}
	forbidden, err := json.Marshal(r.Forbidden)
	if err != nil {
		return err
	}
	exec := s.Pool.Exec
	if tx, ok := workitem.TxFromContext(ctx); ok {
		exec = func(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
			return tx.Exec(ctx, sql, args...)
		}
	}
	_, err = exec(ctx, `
		INSERT INTO factory_publications (work_item_id, workspace_id, factory_id, repo, base_branch, branch, stage, run_id,
			base_sha, commit_sha, tree_sha, card, forbidden, closes)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14)
		ON CONFLICT (work_item_id) DO UPDATE SET
			stage = EXCLUDED.stage, run_id = EXCLUDED.run_id, base_sha = EXCLUDED.base_sha, commit_sha = EXCLUDED.commit_sha,
			tree_sha = EXCLUDED.tree_sha, card = EXCLUDED.card, forbidden = EXCLUDED.forbidden,
			state = 'pending', attempts = 0, last_error = '', ci_state = '', next_at = NOW(), updated_at = NOW()`,
		r.WorkItemID, r.WorkspaceID, r.FactoryID, r.Repo, r.Base, r.Branch, r.Stage, r.RunID, r.BaseSHA, r.CommitSHA, r.TreeSHA, card, forbidden, r.Closes)
	return err
}

// claimFor is how long a publication belongs to the gateway that took it.
const claimFor = 5 * time.Minute

// Claim takes the publications that are due. Another gateway skips them.
func (s *PostgresStore) Claim(ctx context.Context, limit int) ([]Row, error) {
	rows, err := s.Pool.Query(ctx, `
		UPDATE factory_publications SET next_at = NOW() + make_interval(secs => $1)
		WHERE work_item_id IN (
			SELECT work_item_id FROM factory_publications
			WHERE state IN ('pending', 'open', 'revising') AND next_at <= NOW()
			ORDER BY next_at LIMIT $2 FOR UPDATE SKIP LOCKED)
		RETURNING `+columns, claimFor.Seconds(), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Row
	for rows.Next() {
		r, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// Save stores the progress of a claimed publication and when to look again. If
// the agent finished another version in the meantime, that one stays queued.
func (s *PostgresStore) Save(ctx context.Context, r Row, after time.Duration) error {
	if r.Files == nil {
		r.Files = []string{}
	}
	files, err := json.Marshal(r.Files)
	if err != nil {
		return err
	}
	_, err = s.Pool.Exec(ctx, `
		UPDATE factory_publications SET state = $3, attempts = $4, last_error = $5, head_sha = $6, pr_number = $7, pr_url = $8,
			merge_sha = $9, ci_state = $10, revisions = $11, seen_review_id = $12, next_at = NOW() + make_interval(secs => $13),
			files = $14, closed_reason = $15, changed_by_person = $16, updated_at = NOW(),
			ended_at = CASE WHEN $3 IN ('merged', 'closed') THEN COALESCE(ended_at, NOW()) END
		WHERE work_item_id = $1 AND commit_sha = $2`,
		r.WorkItemID, r.CommitSHA, r.State, r.Attempts, r.LastError, r.HeadSHA, r.PRNumber, r.PRURL,
		r.MergeSHA, r.CIState, r.Revisions, r.SeenReviewID, after.Seconds(), files, r.ClosedReason, r.ChangedByPerson)
	return err
}

// Get returns the publication of a work item, or nil.
func (s *PostgresStore) Get(ctx context.Context, workItemID string) (*Row, error) {
	r, err := scan(s.Pool.QueryRow(ctx, `SELECT `+columns+` FROM factory_publications WHERE work_item_id = $1`, workItemID))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return &r, err
}

// List returns the newest publications of a factory.
func (s *PostgresStore) List(ctx context.Context, factoryID string, limit int) ([]Row, error) {
	rows, err := s.Pool.Query(ctx, `SELECT `+columns+` FROM factory_publications WHERE factory_id = $1 ORDER BY created_at DESC LIMIT $2`, factoryID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Row{}
	for rows.Next() {
		r, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// OpenPRs counts the pull requests of a factory that wait for a person.
func (s *PostgresStore) OpenPRs(ctx context.Context, factoryID string) (int, error) {
	var n int
	err := s.Pool.QueryRow(ctx, `SELECT count(*) FROM factory_publications WHERE factory_id = $1 AND pr_number > 0 AND state IN ('pending', 'open', 'revising')`, factoryID).Scan(&n)
	return n, err
}

// Settings returns the settings of a factory, or the defaults.
func (s *PostgresStore) Settings(ctx context.Context, factoryID string) (Settings, error) {
	out := Settings{Assigners: []string{}, Reviewers: []string{}, MaxOpenPRs: 5}
	policy, err := Policy(ctx, s.Pool, factoryID, "")
	if err != nil {
		return out, err
	}
	out.Acceptance = &policy
	var assigners, reviewers []byte
	err = s.Pool.QueryRow(ctx, `SELECT assigners, reviewers, daily_limit_usd::float8, max_open_prs FROM factory_autonomy_settings WHERE factory_id = $1`, factoryID).
		Scan(&assigners, &reviewers, &out.DailyLimitUSD, &out.MaxOpenPRs)
	if errors.Is(err, pgx.ErrNoRows) {
		return out, nil
	}
	if err != nil {
		return out, err
	}
	return out, errors.Join(json.Unmarshal(assigners, &out.Assigners), json.Unmarshal(reviewers, &out.Reviewers))
}

// SaveSettings stores the settings of a factory.
func (s *PostgresStore) SaveSettings(ctx context.Context, factoryID, workspaceID, by string, v Settings) error {
	assigners, err := json.Marshal(v.Assigners)
	if err != nil {
		return err
	}
	reviewers, err := json.Marshal(v.Reviewers)
	if err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `
			INSERT INTO factory_autonomy_settings (factory_id, workspace_id, assigners, reviewers, daily_limit_usd, max_open_prs, updated_by)
			VALUES ($1,$2,$3,$4,$5,$6,$7)
			ON CONFLICT (factory_id) DO UPDATE SET assigners = EXCLUDED.assigners, reviewers = EXCLUDED.reviewers,
				daily_limit_usd = EXCLUDED.daily_limit_usd, max_open_prs = EXCLUDED.max_open_prs, updated_by = EXCLUDED.updated_by, updated_at = NOW()`,
			factoryID, workspaceID, assigners, reviewers, v.DailyLimitUSD, v.MaxOpenPRs, by); err != nil || v.Acceptance == nil {
			return err
		}
		a := v.Acceptance
		sources, err := json.Marshal(a.Sources)
		if err != nil {
			return err
		}
		paths, err := json.Marshal(a.Paths)
		if err != nil {
			return err
		}
		// Whoever saves a policy grants it anew, so the count starts again.
		_, err = tx.Exec(ctx, `
			INSERT INTO factory_acceptance_policies (factory_id, workspace_id, auto, sources, paths, max_risk, max_open, max_total, expires_at, updated_by)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)
			ON CONFLICT (factory_id) DO UPDATE SET auto = EXCLUDED.auto, sources = EXCLUDED.sources, paths = EXCLUDED.paths,
				max_risk = EXCLUDED.max_risk, max_open = EXCLUDED.max_open, max_total = EXCLUDED.max_total,
				expires_at = EXCLUDED.expires_at, accepted = 0, updated_by = EXCLUDED.updated_by, updated_at = NOW()`,
			factoryID, workspaceID, a.Auto, sources, paths, a.MaxRisk, a.MaxOpen, a.MaxTotal, a.ExpiresAt, by)
		return err
	})
}

// Policy reads the acceptance policy of a factory; lock is "" or a locking
// clause. Without one, a person accepts everything.
func Policy(ctx context.Context, q interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}, factoryID, lock string) (Acceptance, error) {
	a := Acceptance{Sources: []string{}, Paths: []string{}, MaxRisk: "low", MaxOpen: defaultMaxOpen}
	var sources, paths []byte
	err := q.QueryRow(ctx, `SELECT auto, sources, paths, max_risk, max_open, max_total, expires_at, accepted, updated_by, updated_at
		FROM factory_acceptance_policies WHERE factory_id = $1 `+lock, factoryID).
		Scan(&a.Auto, &sources, &paths, &a.MaxRisk, &a.MaxOpen, &a.MaxTotal, &a.ExpiresAt, &a.Accepted, &a.UpdatedBy, &a.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return a, nil
	}
	if err != nil {
		return a, err
	}
	return a, errors.Join(json.Unmarshal(sources, &a.Sources), json.Unmarshal(paths, &a.Paths))
}

// SpentTodayUSD is what the runs of a factory cost since midnight UTC, as far
// as the engines report it.
func (s *PostgresStore) SpentTodayUSD(ctx context.Context, factoryID string) (float64, error) {
	var usd float64
	err := s.Pool.QueryRow(ctx, `
		SELECT COALESCE(SUM(r.cost_usd), 0)
		FROM stage_runs sr JOIN work_items wi ON wi.id = sr.work_item_id JOIN run_state r ON r.run_id = sr.run_id
		WHERE wi.factory_id = $1 AND sr.created_at >= date_trunc('day', NOW() AT TIME ZONE 'UTC') AT TIME ZONE 'UTC'`, factoryID).Scan(&usd)
	return usd, err
}

// BaseOf returns the branch a factory publishes to, or "" if it does not.
func BaseOf(tree *definition.Tree) string { return workitem.ParsePublishSettings(tree).Base }

// Merged returns the merged changes whose aftermath is still open.
func (s *PostgresStore) Merged(ctx context.Context) ([]Row, error) {
	rows, err := s.Pool.Query(ctx, `SELECT `+columns+` FROM factory_publications WHERE state = 'merged' AND aftermath = '' AND ended_at > NOW() - INTERVAL '14 days' ORDER BY ended_at LIMIT 50`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Row
	for rows.Next() {
		r, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// SetAftermath closes the watch after a merge. It reports false if another
// gateway did that already.
func (s *PostgresStore) SetAftermath(ctx context.Context, workItemID, aftermath string) (bool, error) {
	tag, err := s.Pool.Exec(ctx, `UPDATE factory_publications SET aftermath = $2, updated_at = NOW() WHERE work_item_id = $1 AND aftermath = ''`, workItemID, aftermath)
	return err == nil && tag.RowsAffected() == 1, err
}
