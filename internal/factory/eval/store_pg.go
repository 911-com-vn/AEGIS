package eval

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// PostgresStore implements Store against 0019_scorers_benchmarks.sql.
type PostgresStore struct {
	pool *pgxpool.Pool
}

func NewPostgresStore(pool *pgxpool.Pool) *PostgresStore { return &PostgresStore{pool: pool} }

var _ Store = (*PostgresStore)(nil)

func nullStr(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func strPtrFrom(v *string) string {
	if v == nil {
		return ""
	}
	return *v
}

func nullFloat(p *float64) any {
	if p == nil {
		return nil
	}
	return *p
}

func nullBool(p *bool) any {
	if p == nil {
		return nil
	}
	return *p
}

func jsonBytes(v any) []byte {
	if v == nil {
		return []byte("{}")
	}
	b, err := json.Marshal(v)
	if err != nil {
		return []byte("{}")
	}
	return b
}

func mapFromJSON(v any) map[string]any {
	b, ok := v.([]byte)
	if !ok {
		return map[string]any{}
	}
	out := map[string]any{}
	_ = json.Unmarshal(b, &out)
	return out
}

func sliceFromJSON(v any) []any {
	b, ok := v.([]byte)
	if !ok {
		return []any{}
	}
	var out []any
	_ = json.Unmarshal(b, &out)
	if out == nil {
		out = []any{}
	}
	return out
}

func stringSliceFromJSON(v any) []string {
	b, ok := v.([]byte)
	if !ok {
		return []string{}
	}
	var out []string
	_ = json.Unmarshal(b, &out)
	if out == nil {
		out = []string{}
	}
	return out
}

func pgErrCode(err error) string {
	var pe *pgconn.PgError
	if errors.As(err, &pe) {
		return pe.Code
	}
	return ""
}

func mapPGError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if pgErrCode(err) == "23505" {
		return ErrConflict
	}
	return err
}

const scorerSelectCols = `id, workspace_id, factory_id, definition_snapshot_id, scorer_slug,
	scorer_name, scorer_sha256, target_kind, worker_slug, stage, stage_run_id, work_item_id,
	run_id, trial_id, subject_kind, subject_id, status, classification, score, passed, reasoning,
	judge_provider, judge_model, judge_route, input_tokens, output_tokens, cost_tenths,
	budget_task_id, budget_error, sampled, trigger, attempt, error_code, error_message,
	dedupe_key, is_current, supersedes_id, lease_expires_at, created_at, completed_at`

func scanScorer(row pgx.Row) (ScorerResult, error) {
	var r ScorerResult
	var (
		name, worker, stage, stageRun, workItem, run, trial, class, reasoning *string
		provider, model, route, budgetErr, errCode, errMsg, supersedes        *string
		inTok, outTok                                                         *int
		cost                                                                  *int64
	)
	err := row.Scan(
		&r.ID, &r.WorkspaceID, &r.FactoryID, &r.DefinitionSnapshotID, &r.ScorerSlug,
		&name, &r.ScorerSHA256, &r.TargetKind, &worker, &stage,
		&stageRun, &workItem, &run, &trial, &r.SubjectKind, &r.SubjectID,
		&r.Status, &class, &r.Score, &r.Passed, &reasoning,
		&provider, &model, &route, &inTok, &outTok,
		&cost, &r.BudgetTaskID, &budgetErr, &r.Sampled, &r.Trigger,
		&r.Attempt, &errCode, &errMsg, &r.DedupeKey, &r.IsCurrent,
		&supersedes, &r.LeaseExpiresAt, &r.CreatedAt, &r.CompletedAt,
	)
	if err != nil {
		return r, mapPGError(err)
	}
	r.ScorerName, r.WorkerSlug, r.Stage = strPtrFrom(name), strPtrFrom(worker), strPtrFrom(stage)
	r.StageRunID, r.WorkItemID, r.RunID = strPtrFrom(stageRun), strPtrFrom(workItem), strPtrFrom(run)
	r.TrialID, r.Classification, r.Reasoning = strPtrFrom(trial), strPtrFrom(class), strPtrFrom(reasoning)
	r.JudgeProvider, r.JudgeModel, r.JudgeRoute = strPtrFrom(provider), strPtrFrom(model), strPtrFrom(route)
	r.BudgetError, r.ErrorCode, r.ErrorMessage = strPtrFrom(budgetErr), strPtrFrom(errCode), strPtrFrom(errMsg)
	r.SupersedesID = strPtrFrom(supersedes)
	if inTok != nil {
		r.InputTokens = *inTok
	}
	if outTok != nil {
		r.OutputTokens = *outTok
	}
	if cost != nil {
		r.CostTenths = *cost
	}
	return r, nil
}

func (s *PostgresStore) InsertScorerResult(ctx context.Context, r ScorerResult) (ScorerResult, bool, error) {
	if s.pool == nil {
		return ScorerResult{}, false, ErrEvalUnavailable
	}
	row := s.pool.QueryRow(ctx, `INSERT INTO scorer_results (
		`+scorerSelectCols+`) VALUES (
		$1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,
		$21,$22,$23,$24,$25,$26,$27,$28,$29,$30,$31,$32,$33,$34,$35,$36,$37,$38,$39,$40)
		ON CONFLICT (dedupe_key) DO NOTHING RETURNING `+scorerSelectCols,
		r.ID, r.WorkspaceID, r.FactoryID, r.DefinitionSnapshotID, r.ScorerSlug,
		nullStr(r.ScorerName), r.ScorerSHA256, r.TargetKind, nullStr(r.WorkerSlug),
		nullStr(r.Stage), nullStr(r.StageRunID), nullStr(r.WorkItemID), nullStr(r.RunID),
		nullStr(r.TrialID), r.SubjectKind, r.SubjectID, r.Status, nullStr(r.Classification),
		nullFloat(r.Score), nullBool(r.Passed), nullStr(r.Reasoning),
		nullStr(r.JudgeProvider), nullStr(r.JudgeModel), nullStr(r.JudgeRoute),
		nullInt(r.InputTokens), nullInt(r.OutputTokens), r.CostTenths, r.BudgetTaskID,
		nullStr(r.BudgetError), r.Sampled, r.Trigger, r.Attempt, nullStr(r.ErrorCode),
		nullStr(r.ErrorMessage), r.DedupeKey, r.IsCurrent, nullStr(r.SupersedesID),
		r.LeaseExpiresAt, r.CreatedAt, r.CompletedAt,
	)
	out, err := scanScorer(row)
	if errors.Is(err, pgx.ErrNoRows) {
		// Conflict: return existing row.
		prev, serr := scanScorer(s.pool.QueryRow(ctx, `SELECT `+scorerSelectCols+` FROM scorer_results WHERE dedupe_key=$1`, r.DedupeKey))
		return prev, false, serr
	}
	return out, err == nil, err
}

func nullInt(v int) any {
	if v == 0 {
		return nil
	}
	return v
}

func (s *PostgresStore) GetScorerResult(ctx context.Context, id string) (ScorerResult, error) {
	return scanScorer(s.pool.QueryRow(ctx, `SELECT `+scorerSelectCols+` FROM scorer_results WHERE id=$1`, id))
}

func (s *PostgresStore) ListScorerResults(ctx context.Context, f ScorerResultFilter) ([]ScorerResult, error) {
	conds := []string{"1=1"}
	args := []any{}
	add := func(col string, val any) {
		args = append(args, val)
		conds = append(conds, col+"=$"+itoa(len(args)))
	}
	current := true
	if f.Current != nil {
		current = *f.Current
	}
	add("is_current", current)
	if f.FactoryID != "" {
		add("factory_id", f.FactoryID)
	}
	if f.RunID != "" {
		add("run_id", f.RunID)
	}
	if f.WorkItemID != "" {
		add("work_item_id", f.WorkItemID)
	}
	if f.WorkerSlug != "" {
		add("worker_slug", f.WorkerSlug)
	}
	if f.Stage != "" {
		add("stage", f.Stage)
	}
	if f.TrialID != "" {
		add("trial_id", f.TrialID)
	}
	if f.Status != "" {
		add("status", f.Status)
	}
	if f.Trigger != "" {
		add("trigger", f.Trigger)
	}
	if f.Passed != nil {
		add("passed", *f.Passed)
	}
	if f.Since != nil {
		add("created_at >=", *f.Since)
	}
	if f.Until != nil {
		add("created_at <=", *f.Until)
	}
	if f.Cursor != "" {
		args = append(args, f.Cursor)
		conds = append(conds, "id < $"+itoa(len(args)))
	}
	limit := f.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	args = append(args, limit)
	q := `SELECT ` + scorerSelectCols + ` FROM scorer_results WHERE ` + strings.Join(conds, " AND ") +
		` ORDER BY created_at DESC, id DESC LIMIT $` + itoa(len(args))
	rows, err := s.pool.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ScorerResult{}
	for rows.Next() {
		r, serr := scanScorer(rows)
		if serr != nil {
			return nil, serr
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *PostgresStore) ClaimScorerResult(ctx context.Context, id string, maxAttempt int, lease time.Duration, now time.Time) (*ScorerResult, error) {
	r, err := scanScorer(s.pool.QueryRow(ctx, `UPDATE scorer_results SET
		status='running', attempt=attempt+1, lease_expires_at=$2
		WHERE id=$1 AND (status='queued' OR (status='running' AND lease_expires_at < $3))
		AND attempt < $4 RETURNING `+scorerSelectCols, id, now.Add(lease), now, maxAttempt))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &r, nil
}

func (s *PostgresStore) SaveScorerResult(ctx context.Context, r ScorerResult) error {
	_, err := s.pool.Exec(ctx, `UPDATE scorer_results SET
		status=$2, classification=$3, score=$4, passed=$5, reasoning=$6,
		judge_provider=$7, judge_model=$8, judge_route=$9, input_tokens=$10,
		output_tokens=$11, cost_tenths=$12, budget_error=$13, attempt=$14,
		error_code=$15, error_message=$16, is_current=$17, lease_expires_at=NULL,
		completed_at=$18 WHERE id=$1`,
		r.ID, r.Status, nullStr(r.Classification), nullFloat(r.Score), nullBool(r.Passed),
		nullStr(r.Reasoning), nullStr(r.JudgeProvider), nullStr(r.JudgeModel),
		nullStr(r.JudgeRoute), nullInt(r.InputTokens), nullInt(r.OutputTokens),
		r.CostTenths, nullStr(r.BudgetError), r.Attempt, nullStr(r.ErrorCode),
		nullStr(r.ErrorMessage), r.IsCurrent, r.CompletedAt,
	)
	return mapPGError(err)
}

func (s *PostgresStore) SupersedeCurrent(ctx context.Context, r ScorerResult) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	_, err = tx.Exec(ctx, `UPDATE scorer_results SET is_current=FALSE, supersedes_id=$5
		WHERE factory_id=$1 AND scorer_slug=$2 AND subject_kind=$3 AND subject_id=$4
		AND is_current=TRUE AND id <> $5`,
		r.FactoryID, r.ScorerSlug, r.SubjectKind, r.SubjectID, r.ID)
	if err != nil {
		return err
	}
	if err := s.saveScorerTx(ctx, tx, r); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s *PostgresStore) saveScorerTx(ctx context.Context, tx pgx.Tx, r ScorerResult) error {
	_, err := tx.Exec(ctx, `UPDATE scorer_results SET
		status=$2, classification=$3, score=$4, passed=$5, reasoning=$6,
		judge_provider=$7, judge_model=$8, judge_route=$9, input_tokens=$10,
		output_tokens=$11, cost_tenths=$12, budget_error=$13, attempt=$14,
		error_code=$15, error_message=$16, is_current=$17, lease_expires_at=NULL,
		completed_at=$18 WHERE id=$1`,
		r.ID, r.Status, nullStr(r.Classification), nullFloat(r.Score), nullBool(r.Passed),
		nullStr(r.Reasoning), nullStr(r.JudgeProvider), nullStr(r.JudgeModel),
		nullStr(r.JudgeRoute), nullInt(r.InputTokens), nullInt(r.OutputTokens),
		r.CostTenths, nullStr(r.BudgetError), r.Attempt, nullStr(r.ErrorCode),
		nullStr(r.ErrorMessage), r.IsCurrent, r.CompletedAt,
	)
	return err
}

func (s *PostgresStore) StaleScorerResults(ctx context.Context, before time.Time, limit int) ([]ScorerResult, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+scorerSelectCols+` FROM scorer_results
		WHERE status IN ('queued','running') AND (lease_expires_at IS NULL OR lease_expires_at < $1)
		ORDER BY created_at ASC LIMIT $2`, before, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ScorerResult{}
	for rows.Next() {
		r, serr := scanScorer(rows)
		if serr != nil {
			return nil, serr
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *PostgresStore) Stats24h(ctx context.Context, factoryID, scorerSlug string, now time.Time) (ScorerStats, error) {
	var st ScorerStats
	err := s.pool.QueryRow(ctx, `SELECT
		count(*)::int,
		count(*) FILTER (WHERE status='succeeded')::int,
		count(*) FILTER (WHERE status='unknown')::int,
		count(*) FILTER (WHERE passed=TRUE)::int
		FROM scorer_results WHERE factory_id=$1 AND scorer_slug=$2 AND is_current=TRUE
		AND created_at >= $3`, factoryID, scorerSlug, now.Add(-24*time.Hour)).
		Scan(&st.Scored, &st.Succeeded, &st.Unknown, &st.Passed)
	if err != nil {
		return ScorerStats{}, err
	}
	if st.Succeeded > 0 {
		st.PassRate = float64(st.Passed) / float64(st.Succeeded)
	}
	return st, nil
}

func (s *PostgresStore) UpsertBenchmarkSuite(ctx context.Context, suite BenchmarkSuiteRecord, tasks []BenchmarkTaskRecord) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	_, err = tx.Exec(ctx, `INSERT INTO benchmark_suites (
		id, workspace_id, factory_id, definition_snapshot_id, suite_slug, name, description,
		target_kind, target_ref, suite_sha256, manifest) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11)
		ON CONFLICT (definition_snapshot_id, suite_slug) DO UPDATE SET
			name=EXCLUDED.name, description=EXCLUDED.description, target_kind=EXCLUDED.target_kind,
			target_ref=EXCLUDED.target_ref, suite_sha256=EXCLUDED.suite_sha256, manifest=EXCLUDED.manifest`,
		suite.ID, suite.WorkspaceID, suite.FactoryID, suite.DefinitionSnapshotID, suite.SuiteSlug,
		suite.Name, nullStr(suite.Description), suite.TargetKind, nullStr(suite.TargetRef),
		suite.SuiteSHA256, jsonBytes(suite.Manifest))
	if err != nil {
		return err
	}
	var suiteID string
	if err := tx.QueryRow(ctx, `SELECT id FROM benchmark_suites WHERE definition_snapshot_id=$1 AND suite_slug=$2`,
		suite.DefinitionSnapshotID, suite.SuiteSlug).Scan(&suiteID); err != nil {
		return err
	}
	if len(tasks) > 0 {
		var batch pgx.Batch
		for _, t := range tasks {
			batch.Queue(`INSERT INTO benchmark_tasks (
			id, suite_id, task_slug, position, title, prompt, success_criteria, tags,
			starting_repo_refs, task_sha256) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)
			ON CONFLICT (suite_id, task_slug) DO UPDATE SET
				position=EXCLUDED.position, title=EXCLUDED.title, prompt=EXCLUDED.prompt,
				success_criteria=EXCLUDED.success_criteria, tags=EXCLUDED.tags,
				starting_repo_refs=EXCLUDED.starting_repo_refs, task_sha256=EXCLUDED.task_sha256`,
				t.ID, suiteID, t.TaskSlug, t.Position, t.Title, t.Prompt, t.SuccessCriteria,
				jsonBytes(t.Tags), jsonBytes(t.StartingRepoRefs), t.TaskSHA256)
		}
		br := tx.SendBatch(ctx, &batch)
		for range tasks {
			if _, err := br.Exec(); err != nil {
				_ = br.Close()
				return err
			}
		}
		if err := br.Close(); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

func (s *PostgresStore) GetBenchmarkSuite(ctx context.Context, definitionSnapshotID, suiteSlug string) (BenchmarkSuiteRecord, []BenchmarkTaskRecord, error) {
	var suite BenchmarkSuiteRecord
	var desc, ref *string
	var manifest []byte
	err := s.pool.QueryRow(ctx, `SELECT id, workspace_id, factory_id, definition_snapshot_id, suite_slug,
		name, description, target_kind, target_ref, suite_sha256, manifest, created_at
		FROM benchmark_suites WHERE definition_snapshot_id=$1 AND suite_slug=$2`,
		definitionSnapshotID, suiteSlug).Scan(
		&suite.ID, &suite.WorkspaceID, &suite.FactoryID, &suite.DefinitionSnapshotID,
		&suite.SuiteSlug, &suite.Name, &desc, &suite.TargetKind, &ref, &suite.SuiteSHA256,
		&manifest, &suite.CreatedAt)
	if err != nil {
		return BenchmarkSuiteRecord{}, nil, mapPGError(err)
	}
	suite.Description, suite.TargetRef = strPtrFrom(desc), strPtrFrom(ref)
	suite.Manifest = mapFromJSON(manifest)
	rows, err := s.pool.Query(ctx, `SELECT id, suite_id, task_slug, position, title, prompt,
		success_criteria, tags, starting_repo_refs, task_sha256, created_at
		FROM benchmark_tasks WHERE suite_id=$1 ORDER BY position ASC`, suite.ID)
	if err != nil {
		return BenchmarkSuiteRecord{}, nil, err
	}
	defer rows.Close()
	tasks := []BenchmarkTaskRecord{}
	for rows.Next() {
		var t BenchmarkTaskRecord
		var tags, refs []byte
		if err := rows.Scan(&t.ID, &t.SuiteID, &t.TaskSlug, &t.Position, &t.Title, &t.Prompt,
			&t.SuccessCriteria, &tags, &refs, &t.TaskSHA256, &t.CreatedAt); err != nil {
			return BenchmarkSuiteRecord{}, nil, err
		}
		t.Tags = stringSliceFromJSON(tags)
		t.StartingRepoRefs = sliceFromJSON(refs)
		tasks = append(tasks, t)
	}
	return suite, tasks, rows.Err()
}

func (s *PostgresStore) ListBenchmarkSuites(ctx context.Context, definitionSnapshotID string) ([]BenchmarkSuiteRecord, error) {
	q := `SELECT id, workspace_id, factory_id, definition_snapshot_id, suite_slug, name,
		description, target_kind, target_ref, suite_sha256, manifest, created_at FROM benchmark_suites`
	args := []any{}
	if definitionSnapshotID != "" {
		q += ` WHERE definition_snapshot_id=$1`
		args = append(args, definitionSnapshotID)
	}
	q += ` ORDER BY suite_slug ASC`
	rows, err := s.pool.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []BenchmarkSuiteRecord{}
	for rows.Next() {
		var suite BenchmarkSuiteRecord
		var desc, ref *string
		var manifest []byte
		if err := rows.Scan(&suite.ID, &suite.WorkspaceID, &suite.FactoryID,
			&suite.DefinitionSnapshotID, &suite.SuiteSlug, &suite.Name, &desc,
			&suite.TargetKind, &ref, &suite.SuiteSHA256, &manifest, &suite.CreatedAt); err != nil {
			return nil, err
		}
		suite.Description, suite.TargetRef = strPtrFrom(desc), strPtrFrom(ref)
		suite.Manifest = mapFromJSON(manifest)
		out = append(out, suite)
	}
	return out, rows.Err()
}

func (s *PostgresStore) CreateBenchmarkRun(ctx context.Context, run BenchmarkRun, trials []BenchmarkTrial) (BenchmarkRun, []BenchmarkTrial, bool, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return BenchmarkRun{}, nil, false, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if run.IdempotencyKey != "" {
		var existingID string
		err := tx.QueryRow(ctx, `SELECT id FROM benchmark_runs
			WHERE workspace_id=$1 AND factory_id=$2 AND idempotency_key=$3`,
			run.WorkspaceID, run.FactoryID, run.IdempotencyKey).Scan(&existingID)
		if err == nil {
			prev, gerr := s.GetBenchmarkRun(ctx, existingID)
			if gerr != nil {
				return BenchmarkRun{}, nil, false, gerr
			}
			tRows, _, terr := s.ListTrials(ctx, existingID, "", 200)
			return prev, tRows, true, terr
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return BenchmarkRun{}, nil, false, err
		}
	}
	_, err = tx.Exec(ctx, `INSERT INTO benchmark_runs (
		id, workspace_id, factory_id, definition_snapshot_id, suite_id, suite_slug, status,
		params, trials_total, budget_usd, judge_budget_usd, run_cost_tenths, judge_cost_tenths,
		idempotency_key, created_by, created_at, started_at, completed_at, error_code, error_message)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,0,0,$12,$13,$14,$15,$16,$17,$18)`,
		run.ID, run.WorkspaceID, run.FactoryID, run.DefinitionSnapshotID, run.SuiteID,
		run.SuiteSlug, run.Status, jsonBytes(run.Params), run.TrialsTotal, run.BudgetUSD,
		run.JudgeBudgetUSD, nullStr(run.IdempotencyKey), run.CreatedBy, run.CreatedAt,
		run.StartedAt, run.CompletedAt, nullStr(run.ErrorCode), nullStr(run.ErrorMessage))
	if err != nil {
		return BenchmarkRun{}, nil, false, mapPGError(err)
	}
	if len(trials) > 0 {
		var batch pgx.Batch
		for _, t := range trials {
			batch.Queue(`INSERT INTO benchmark_trials (
			id, benchmark_run_id, suite_id, task_id, configuration_name, repetition, status,
			run_id, work_item_id, task_budget_task_id, cost_tenths, judge_cost_tenths,
			duration_ms, correctness_classification, correctness_passed, correctness_score,
			error_code, created_at, started_at, completed_at)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,0,0,$11,$12,$13,$14,$15,$16,$17,$18)`,
				t.ID, run.ID, t.SuiteID, t.TaskID, t.ConfigurationName, t.Repetition, t.Status,
				nullStr(t.RunID), nullStr(t.WorkItemID), nullStr(t.TaskBudgetTaskID),
				t.DurationMs, nullStr(t.CorrectnessClass), nullBool(t.CorrectnessPassed),
				nullFloat(t.CorrectnessScore), nullStr(t.ErrorCode), t.CreatedAt, t.StartedAt, t.CompletedAt)
		}
		br := tx.SendBatch(ctx, &batch)
		for range trials {
			if _, err := br.Exec(); err != nil {
				_ = br.Close()
				return BenchmarkRun{}, nil, false, mapPGError(err)
			}
		}
		if err := br.Close(); err != nil {
			return BenchmarkRun{}, nil, false, mapPGError(err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return BenchmarkRun{}, nil, false, err
	}
	return run, trials, false, nil
}

func (s *PostgresStore) GetBenchmarkRun(ctx context.Context, id string) (BenchmarkRun, error) {
	var r BenchmarkRun
	var params []byte
	var idem, ec, em *string
	err := s.pool.QueryRow(ctx, `SELECT id, workspace_id, factory_id, definition_snapshot_id,
		suite_id, suite_slug, status, params, trials_total, budget_usd, judge_budget_usd,
		run_cost_tenths, judge_cost_tenths, idempotency_key, created_by, created_at,
		started_at, completed_at, error_code, error_message FROM benchmark_runs WHERE id=$1`, id).
		Scan(&r.ID, &r.WorkspaceID, &r.FactoryID, &r.DefinitionSnapshotID, &r.SuiteID,
			&r.SuiteSlug, &r.Status, &params, &r.TrialsTotal, &r.BudgetUSD, &r.JudgeBudgetUSD,
			&r.RunCostTenths, &r.JudgeCostTenths, &idem, &r.CreatedBy, &r.CreatedAt,
			&r.StartedAt, &r.CompletedAt, &ec, &em)
	if err != nil {
		return BenchmarkRun{}, mapPGError(err)
	}
	r.IdempotencyKey, r.ErrorCode, r.ErrorMessage = strPtrFrom(idem), strPtrFrom(ec), strPtrFrom(em)
	r.Params = mapFromJSON(params)
	return r, nil
}

func (s *PostgresStore) ListBenchmarkRuns(ctx context.Context, factoryID string, limit int) ([]BenchmarkRun, error) {
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	rows, err := s.pool.Query(ctx, `SELECT id, workspace_id, factory_id, definition_snapshot_id,
		suite_id, suite_slug, status, params, trials_total, budget_usd, judge_budget_usd,
		run_cost_tenths, judge_cost_tenths, idempotency_key, created_by, created_at,
		started_at, completed_at, error_code, error_message
		FROM benchmark_runs WHERE factory_id=$1 ORDER BY created_at DESC LIMIT $2`, factoryID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []BenchmarkRun{}
	for rows.Next() {
		var r BenchmarkRun
		var params []byte
		var idem, ec, em *string
		if err := rows.Scan(&r.ID, &r.WorkspaceID, &r.FactoryID, &r.DefinitionSnapshotID,
			&r.SuiteID, &r.SuiteSlug, &r.Status, &params, &r.TrialsTotal, &r.BudgetUSD,
			&r.JudgeBudgetUSD, &r.RunCostTenths, &r.JudgeCostTenths, &idem, &r.CreatedBy,
			&r.CreatedAt, &r.StartedAt, &r.CompletedAt, &ec, &em); err != nil {
			return nil, err
		}
		r.IdempotencyKey, r.ErrorCode, r.ErrorMessage = strPtrFrom(idem), strPtrFrom(ec), strPtrFrom(em)
		r.Params = mapFromJSON(params)
		out = append(out, r)
	}
	return out, rows.Err()
}

const trialSelectCols = `id, benchmark_run_id, suite_id, task_id, configuration_name, repetition,
	status, run_id, work_item_id, task_budget_task_id, cost_tenths, judge_cost_tenths,
	duration_ms, correctness_classification, correctness_passed, correctness_score,
	error_code, created_at, started_at, completed_at`

func (s *PostgresStore) ListActiveBenchmarkRuns(ctx context.Context, limit int) ([]BenchmarkRun, error) {
	if limit <= 0 || limit > 100 {
		limit = 100
	}
	rows, err := s.pool.Query(ctx, `SELECT id, workspace_id, factory_id, definition_snapshot_id,
		suite_id, suite_slug, status, params, trials_total, budget_usd, judge_budget_usd,
		run_cost_tenths, judge_cost_tenths, idempotency_key, created_by, created_at,
		started_at, completed_at, error_code, error_message
		FROM benchmark_runs WHERE status IN ('queued','running') ORDER BY created_at LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []BenchmarkRun{}
	for rows.Next() {
		var r BenchmarkRun
		var params []byte
		var idem, ec, em *string
		if err := rows.Scan(&r.ID, &r.WorkspaceID, &r.FactoryID, &r.DefinitionSnapshotID,
			&r.SuiteID, &r.SuiteSlug, &r.Status, &params, &r.TrialsTotal, &r.BudgetUSD,
			&r.JudgeBudgetUSD, &r.RunCostTenths, &r.JudgeCostTenths, &idem, &r.CreatedBy,
			&r.CreatedAt, &r.StartedAt, &r.CompletedAt, &ec, &em); err != nil {
			return nil, err
		}
		r.IdempotencyKey, r.ErrorCode, r.ErrorMessage = strPtrFrom(idem), strPtrFrom(ec), strPtrFrom(em)
		r.Params = mapFromJSON(params)
		out = append(out, r)
	}
	return out, rows.Err()
}



func scanTrial(row pgx.Row) (BenchmarkTrial, error) {
	var t BenchmarkTrial
	var runID, wiID, btID, cc, ec *string
	err := row.Scan(&t.ID, &t.BenchmarkRunID, &t.SuiteID, &t.TaskID, &t.ConfigurationName,
		&t.Repetition, &t.Status, &runID, &wiID, &btID, &t.CostTenths, &t.JudgeCostTenths,
		&t.DurationMs, &cc, &t.CorrectnessPassed, &t.CorrectnessScore, &ec,
		&t.CreatedAt, &t.StartedAt, &t.CompletedAt)
	t.RunID, t.WorkItemID, t.TaskBudgetTaskID = strPtrFrom(runID), strPtrFrom(wiID), strPtrFrom(btID)
	t.CorrectnessClass, t.ErrorCode = strPtrFrom(cc), strPtrFrom(ec)
	return t, mapPGError(err)
}

func buildListTrialsQuery(runID, cursor string, limit int) (string, []any) {
	if cursor != "" {
		return `SELECT ` + trialSelectCols + ` FROM benchmark_trials
			WHERE benchmark_run_id=$1 AND id > $2
			ORDER BY configuration_name, repetition, id LIMIT $3`, []any{runID, cursor, limit + 1}
	}
	return `SELECT ` + trialSelectCols + ` FROM benchmark_trials
		WHERE benchmark_run_id=$1
		ORDER BY configuration_name, repetition, id LIMIT $2`, []any{runID, limit + 1}
}

func (s *PostgresStore) ListTrials(ctx context.Context, runID, cursor string, limit int) ([]BenchmarkTrial, string, error) {
	if limit <= 0 || limit > 200 {
		limit = 200
	}
	q, args := buildListTrialsQuery(runID, cursor, limit)
	rows, err := s.pool.Query(ctx, q, args...)
	if err != nil {
		return nil, "", err
	}
	defer rows.Close()
	out := []BenchmarkTrial{}
	for rows.Next() {
		t, serr := scanTrial(rows)
		if serr != nil {
			return nil, "", serr
		}
		out = append(out, t)
	}
	if err := rows.Err(); err != nil {
		return nil, "", err
	}
	var next string
	if len(out) > limit {
		next = out[limit-1].ID
		out = out[:limit]
	}
	return out, next, nil
}

// ClaimTrials atomically claims up to (maxParallel - active) queued trials for a run.
func (s *PostgresStore) ClaimTrials(ctx context.Context, runID string, maxParallel int, now time.Time, limit int) ([]BenchmarkTrial, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var active int
	if err := tx.QueryRow(ctx, `SELECT count(*)::int FROM benchmark_trials
		WHERE benchmark_run_id=$1 AND status IN ('dispatching','running')`, runID).Scan(&active); err != nil {
		return nil, err
	}
	slots := maxParallel - active
	if slots <= 0 {
		return nil, nil
	}
	if limit > 0 && limit < slots {
		slots = limit
	}
	rows, err := tx.Query(ctx, `UPDATE benchmark_trials SET status='dispatching', started_at=$2
		WHERE id IN (SELECT id FROM benchmark_trials WHERE benchmark_run_id=$1 AND status='queued'
			ORDER BY created_at, id LIMIT $3 FOR UPDATE SKIP LOCKED)
		RETURNING `+trialSelectCols, runID, now, slots)
	if err != nil {
		return nil, err
	}
	out := []BenchmarkTrial{}
	for rows.Next() {
		t, serr := scanTrial(rows)
		if serr != nil {
			rows.Close()
			return nil, serr
		}
		out = append(out, t)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, tx.Commit(ctx)
}

func (s *PostgresStore) SaveTrial(ctx context.Context, t BenchmarkTrial) error {
	_, err := s.pool.Exec(ctx, `UPDATE benchmark_trials SET status=$2, run_id=$3,
		work_item_id=$4, task_budget_task_id=$5, cost_tenths=$6, judge_cost_tenths=$7,
		duration_ms=$8, correctness_classification=$9, correctness_passed=$10,
		correctness_score=$11, error_code=$12, started_at=$13, completed_at=$14 WHERE id=$1`,
		t.ID, t.Status, nullStr(t.RunID), nullStr(t.WorkItemID), nullStr(t.TaskBudgetTaskID),
		t.CostTenths, t.JudgeCostTenths, t.DurationMs, nullStr(t.CorrectnessClass),
		nullBool(t.CorrectnessPassed), nullFloat(t.CorrectnessScore), nullStr(t.ErrorCode),
		t.StartedAt, t.CompletedAt)
	return mapPGError(err)
}

func (s *PostgresStore) CancelRun(ctx context.Context, runID string, now time.Time) (bool, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	tag, err := tx.Exec(ctx, `UPDATE benchmark_runs SET status='cancelled', completed_at=$2
		WHERE id=$1 AND status NOT IN ('completed','failed','cancelled')`, runID, now)
	if err != nil {
		return false, err
	}
	if tag.RowsAffected() == 0 {
		return false, nil
	}
	_, err = tx.Exec(ctx, `UPDATE benchmark_trials SET status='cancelled', completed_at=$2
		WHERE benchmark_run_id=$1 AND status IN ('queued','dispatching')`, runID, now)
	if err != nil {
		return false, err
	}
	return true, tx.Commit(ctx)
}

func (s *PostgresStore) UpdateRunCosts(ctx context.Context, runID string, runCost, judgeCost int64) error {
	_, err := s.pool.Exec(ctx, `UPDATE benchmark_runs SET run_cost_tenths=$2, judge_cost_tenths=$3 WHERE id=$1`,
		runID, runCost, judgeCost)
	return mapPGError(err)
}

func (s *PostgresStore) SetRunStatus(ctx context.Context, runID, status string, completed bool, now time.Time) error {
	var err error
	if completed {
		_, err = s.pool.Exec(ctx, `UPDATE benchmark_runs SET status=$2, completed_at=$3 WHERE id=$1`, runID, status, now)
	} else {
		_, err = s.pool.Exec(ctx, `UPDATE benchmark_runs SET status=$2, started_at=COALESCE(started_at,$3) WHERE id=$1`, runID, status, now)
	}
	return mapPGError(err)
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}
