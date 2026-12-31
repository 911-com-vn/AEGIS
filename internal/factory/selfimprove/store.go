package selfimprove

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// MemoryStore is the complete in-memory implementation of Store, used for dev
// gateways and deterministic tests. It enforces the active-proposal partial
// unique index and claim/release semantics of migration 0021.
type MemoryStore struct {
	mu              sync.Mutex
	proposals       map[string]Proposal
	failures        map[string]Failure // scorer_result_id -> evidence
	claimed         map[string]string  // scorer_result_id -> proposal_id
	factoryByResult map[string]string  // scorer_result_id -> factory_id (dev feed)
}

func NewMemoryStore() *MemoryStore {
	return &MemoryStore{
		proposals:       map[string]Proposal{},
		failures:        map[string]Failure{},
		claimed:         map[string]string{},
		factoryByResult: map[string]string{},
	}
}

func (s *MemoryStore) RecordFailure(_ context.Context, f Failure) error {
	return s.RecordFactoryFailure(context.Background(), "", f)
}

// RecordFactoryFailure attaches a failure to a factory in MemoryStore.
func (s *MemoryStore) RecordFactoryFailure(_ context.Context, factoryID string, f Failure) error {
	if !f.Passed && f.Status == "succeeded" && f.IsCurrent && f.ScorerResultID != "" {
		s.mu.Lock()
		s.failures[f.ScorerResultID] = f
		if factoryID != "" {
			s.factoryByResult[f.ScorerResultID] = factoryID
		}
		s.mu.Unlock()
	}
	return nil
}

func (s *MemoryStore) CreateProposal(_ context.Context, p Proposal, claim []Failure) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, other := range s.proposals {
		if other.FactoryID == p.FactoryID && WorkerKey(other.WorkerSlug) == WorkerKey(p.WorkerSlug) && IsActive(other.Status) {
			return ErrActiveProposal
		}
	}
	if _, exists := s.proposals[p.ID]; exists {
		return ErrActiveProposal
	}
	claimed := append([]Failure(nil), claim...)
	for _, f := range claimed {
		if f.ScorerResultID == "" {
			continue
		}
		if prev, ok := s.claimed[f.ScorerResultID]; ok && IsActive(s.proposals[prev].Status) {
			return ErrActiveProposal
		}
	}
	s.proposals[p.ID] = p
	for _, f := range claimed {
		if f.ScorerResultID != "" {
			s.claimed[f.ScorerResultID] = p.ID
			// Keep the richer recorded evidence, add the scorer/worker link.
			if existing, ok := s.failures[f.ScorerResultID]; ok {
				if existing.WorkItemID == "" {
					existing.WorkItemID = f.WorkItemID
				}
				if existing.RunID == "" {
					existing.RunID = f.RunID
				}
				if existing.WorkerSlug == "" {
					existing.WorkerSlug = f.WorkerSlug
				}
				if existing.ScorerSlug == "" {
					existing.ScorerSlug = f.ScorerSlug
				}
				s.failures[f.ScorerResultID] = existing
			} else {
				s.failures[f.ScorerResultID] = f
			}
		}
	}
	return nil
}

func (s *MemoryStore) GetProposal(_ context.Context, id string) (Proposal, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.proposals[id]
	if !ok {
		return Proposal{}, ErrNotFound
	}
	return p, nil
}

func (s *MemoryStore) ListProposals(_ context.Context, factoryID, status, worker, cursor string, limit int) ([]Proposal, string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ids := make([]string, 0, len(s.proposals))
	for id := range s.proposals {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool {
		a, b := s.proposals[ids[i]], s.proposals[ids[j]]
		if !a.CreatedAt.Equal(b.CreatedAt) {
			return a.CreatedAt.After(b.CreatedAt)
		}
		return a.ID < b.ID
	})
	out := []Proposal{}
	for _, id := range ids {
		p := s.proposals[id]
		if factoryID != "" && p.FactoryID != factoryID {
			continue
		}
		if status != "" && p.Status != status {
			continue
		}
		if worker != "" && WorkerKey(p.WorkerSlug) != worker {
			continue
		}
		if cursor != "" && p.ID <= cursor {
			continue
		}
		out = append(out, p)
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	next := ""
	if limit > 0 && len(out) == limit {
		next = out[len(out)-1].ID
	}
	return out, next, nil
}

func (s *MemoryStore) ListUnfinished(_ context.Context, before time.Time) ([]Proposal, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []Proposal
	for _, p := range s.proposals {
		if (p.Status == StatusQueued || p.Status == StatusRunning) && p.UpdatedAt.Before(before) {
			out = append(out, p)
		}
	}
	return out, nil
}

func (s *MemoryStore) UpdateProposal(_ context.Context, p Proposal) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.proposals[p.ID]; !ok {
		return ErrNotFound
	}
	if p.ClosedAt == nil && ReleasesFailures(p.Status) {
		t := p.UpdatedAt
		if t.IsZero() {
			t = time.Now().UTC()
		}
		p.ClosedAt = &t
	}
	s.proposals[p.ID] = p
	if ReleasesFailures(p.Status) {
		for id, pid := range s.claimed {
			if pid == p.ID {
				delete(s.claimed, id)
			}
		}
	}
	return nil
}

func (s *MemoryStore) ActiveProposal(_ context.Context, factoryID, worker string) (Proposal, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, p := range s.proposals {
		if p.FactoryID == factoryID && WorkerKey(p.WorkerSlug) == WorkerKey(worker) && IsActive(p.Status) {
			return p, nil
		}
	}
	return Proposal{}, ErrNotFound
}

func (s *MemoryStore) ListFailures(_ context.Context, proposalID string) ([]Failure, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ids := []string{}
	for id, pid := range s.claimed {
		if pid == proposalID {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	out := make([]Failure, 0, len(ids))
	for _, id := range ids {
		out = append(out, s.failures[id])
	}
	return out, nil
}

func (s *MemoryStore) ReleaseFailures(_ context.Context, proposalID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, pid := range s.claimed {
		if pid == proposalID {
			delete(s.claimed, id)
		}
	}
	return nil
}

func (s *MemoryStore) EligibleWorkers(_ context.Context, q EligibilityQuery) ([]WorkerBucket, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	optIn := toStringSet(q.OptInScorers)
	now := q.Now
	if now.IsZero() {
		now = time.Now().UTC()
	}
	threshold := q.Threshold
	if threshold <= 0 {
		threshold = DefaultFailedRunThreshold
	}
	age := q.Age
	if age <= 0 {
		age = FailureAgeDays * 24 * time.Hour
	}
	cooldown := q.Cooldown
	if cooldown <= 0 {
		cooldown = MinCooldown
	}
	cooldownClosed := map[string]time.Time{}
	for _, p := range s.proposals {
		if p.FactoryID != q.FactoryID {
			continue
		}
		switch p.Status {
		case StatusRejected, StatusExpired, StatusFailed, StatusCancelled:
			closed := proposalClosedAt(p)
			wk := WorkerKey(p.WorkerSlug)
			if prev, ok := cooldownClosed[wk]; !ok || closed.After(prev) {
				cooldownClosed[wk] = closed
			}
		}
	}
	groups := map[string]*WorkerBucket{}
	for id, f := range s.failures {
		if _, held := s.claimed[id]; held {
			continue
		}
		if f.Passed || f.Status != "succeeded" || !f.IsCurrent {
			continue
		}
		if len(optIn) > 0 && !optIn[f.ScorerSlug] {
			continue
		}
		if fac := s.factoryByResult[id]; fac != "" && fac != q.FactoryID {
			continue
		}
		worker := WorkerKey(f.WorkerSlug)
		created := f.CreatedAt
		if created.IsZero() {
			created = f.CompletedAt
		}
		g := groups[worker]
		if g == nil {
			g = &WorkerBucket{WorkerSlug: worker, Oldest: created, Trigger: q.Trigger}
			groups[worker] = g
		}
		g.Failures++
		if created.Before(g.Oldest) {
			g.Oldest = created
		}
	}
	out := []WorkerBucket{}
	for _, g := range groups {
		if closed, ok := cooldownClosed[g.WorkerSlug]; ok && now.Sub(closed) < cooldown {
			continue
		}
		hit := q.Trigger == "manual" || g.Failures >= threshold || g.Oldest.Before(now.Add(-age))
		if !hit {
			continue
		}
		if q.Trigger != "manual" {
			if g.Oldest.Before(now.Add(-age)) {
				g.Trigger = "age"
			} else {
				g.Trigger = "threshold"
			}
		}
		out = append(out, *g)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].WorkerSlug < out[j].WorkerSlug })
	return out, nil
}

func (s *MemoryStore) ClaimFailures(_ context.Context, factoryID, worker string, optInScorers []string, limit int) ([]Failure, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	optIn := toStringSet(optInScorers)
	ids := []string{}
	for id, f := range s.failures {
		if _, held := s.claimed[id]; held {
			continue
		}
		if fac := s.factoryByResult[id]; fac != "" && fac != factoryID {
			continue
		}
		if len(optIn) > 0 && !optIn[f.ScorerSlug] {
			continue
		}
		if WorkerKey(f.WorkerSlug) != WorkerKey(worker) {
			continue
		}
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool {
		a, b := s.failures[ids[i]], s.failures[ids[j]]
		if !a.CreatedAt.Equal(b.CreatedAt) {
			return a.CreatedAt.Before(b.CreatedAt)
		}
		return a.ScorerResultID < b.ScorerResultID
	})
	if limit > 0 && len(ids) > limit {
		ids = ids[:limit]
	}
	out := make([]Failure, 0, len(ids))
	for _, id := range ids {
		out = append(out, s.failures[id])
	}
	return out, nil
}

func toStringSet(in []string) map[string]bool {
	out := make(map[string]bool, len(in))
	for _, s := range in {
		out[s] = true
	}
	return out
}

// ---- PostgreSQL store (production) ----------------------------------------

// PostgresStore reads eligibility straight from scorer_results (F18 contract)
// and writes proposals + improvement_failures in one transaction on 0021.
type PostgresStore struct {
	pool *pgxpool.Pool
}

func NewPostgresStore(pool *pgxpool.Pool) *PostgresStore {
	return &PostgresStore{pool: pool}
}

func (s *PostgresStore) RecordFailure(context.Context, Failure) error {
	return fmt.Errorf("PostgresStore aggregates failures directly from scorer_results")
}

func (s *PostgresStore) EligibleWorkers(ctx context.Context, q EligibilityQuery) ([]WorkerBucket, error) {
	threshold := q.Threshold
	if threshold <= 0 {
		threshold = DefaultFailedRunThreshold
	}
	age := q.Age
	if age <= 0 {
		age = FailureAgeDays * 24 * time.Hour
	}
	cooldown := q.Cooldown
	if cooldown <= 0 {
		cooldown = MinCooldown
	}
	rows, err := s.pool.Query(ctx, `
		SELECT COALESCE(sr.worker_slug, '_task') AS worker, count(*)::int AS failures, min(sr.created_at) AS oldest
		FROM scorer_results sr
		WHERE sr.factory_id = $1 AND sr.is_current AND sr.status = 'succeeded' AND sr.passed = false
		  AND ($2::text[] IS NULL OR cardinality($2::text[]) = 0 OR sr.scorer_slug = ANY($2))
		  AND NOT EXISTS (SELECT 1 FROM improvement_failures f JOIN improvement_proposals p ON p.id = f.proposal_id
		                  WHERE f.scorer_result_id = sr.id AND p.status NOT IN ('rejected','expired','failed','cancelled'))
		  AND NOT EXISTS (SELECT 1 FROM improvement_proposals p WHERE p.factory_id = $1
		                  AND p.worker_slug = COALESCE(sr.worker_slug, '_task')
		                  AND p.status IN ('queued','running','evaluating','proposed','pr_opened'))
		  AND NOT EXISTS (SELECT 1 FROM improvement_proposals cp WHERE cp.factory_id = $1
		                  AND cp.worker_slug = COALESCE(sr.worker_slug, '_task')
		                  AND cp.status IN ('rejected','expired','failed','cancelled')
		                  AND COALESCE(cp.closed_at, cp.updated_at) > now() - ($6::bigint * interval '1 second'))
		GROUP BY COALESCE(sr.worker_slug, '_task')
		HAVING $3 = 'manual' OR count(*) >= $4 OR min(sr.created_at) < now() - ($5::bigint * interval '1 second')
		ORDER BY 1`, q.FactoryID, q.OptInScorers, q.Trigger, threshold, int64(age.Seconds()), int64(cooldown.Seconds()))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []WorkerBucket{}
	for rows.Next() {
		var b WorkerBucket
		if err := rows.Scan(&b.WorkerSlug, &b.Failures, &b.Oldest); err != nil {
			return nil, err
		}
		ageCutoff := q.Now.Add(-age)
		if !q.Now.IsZero() && b.Oldest.Before(ageCutoff) {
			b.Trigger = "age"
		} else {
			b.Trigger = "threshold"
		}
		if q.Trigger == "manual" {
			b.Trigger = "manual"
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

func (s *PostgresStore) ClaimFailures(ctx context.Context, factoryID, worker string, optInScorers []string, limit int) ([]Failure, error) {
	if limit <= 0 {
		limit = MaxClaimedFailures
	}
	rows, err := s.pool.Query(ctx, `
		SELECT sr.id, COALESCE(sr.work_item_id,''), COALESCE(sr.run_id,''),
		       COALESCE(sr.worker_slug,'_task'), sr.scorer_slug,
		       COALESCE(sr.classification,''), COALESCE(sr.score,0), COALESCE(sr.reasoning,''),
		       sr.created_at, COALESCE(sr.completed_at, sr.created_at)
		FROM scorer_results sr
		WHERE sr.factory_id = $1 AND COALESCE(sr.worker_slug,'_task') = $2
		  AND sr.is_current AND sr.status = 'succeeded' AND sr.passed = false
		  AND ($3::text[] IS NULL OR cardinality($3::text[]) = 0 OR sr.scorer_slug = ANY($3))
		  AND NOT EXISTS (SELECT 1 FROM improvement_failures f JOIN improvement_proposals p ON p.id = f.proposal_id
		                  WHERE f.scorer_result_id = sr.id AND p.status NOT IN ('rejected','expired','failed','cancelled'))
		ORDER BY sr.created_at ASC, sr.id ASC LIMIT $4`, factoryID, WorkerKey(worker), optInScorers, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Failure{}
	for rows.Next() {
		var f Failure
		if err := rows.Scan(&f.ScorerResultID, &f.WorkItemID, &f.RunID, &f.WorkerSlug,
			&f.ScorerSlug, &f.Classification, &f.Score, &f.Reasoning, &f.CreatedAt, &f.CompletedAt); err != nil {
			return nil, err
		}
		f.Passed, f.Status, f.IsCurrent = false, "succeeded", true
		out = append(out, f)
	}
	return out, rows.Err()
}

func (s *PostgresStore) CreateProposal(ctx context.Context, p Proposal, claim []Failure) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := insertProposal(ctx, tx, p); err != nil {
		return err
	}
	if len(claim) > 0 {
		var batch pgx.Batch
		for _, f := range claim {
			batch.Queue(`INSERT INTO improvement_failures
			(proposal_id, scorer_result_id, work_item_id, run_id, worker_slug, scorer_slug)
			VALUES ($1,$2,NULLIF($3,''),NULLIF($4,''),$5,$6)`,
				p.ID, f.ScorerResultID, f.WorkItemID, f.RunID, WorkerKey(f.WorkerSlug), f.ScorerSlug)
		}
		br := tx.SendBatch(ctx, &batch)
		for range claim {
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

func (s *PostgresStore) UpdateProposal(ctx context.Context, p Proposal) error {
	_, err := s.pool.Exec(ctx, `
		UPDATE improvement_proposals SET
		  status=$2, title=$3, summary_md=$4, proposal_md=$5, diff_patch=$6,
		  files_changed=$7, harness_components=$8, benchmark_run_id=NULLIF($9,''),
		  eval_summary=$10, regression_section=$11, failure_count=$12, run_id=NULLIF($13,''),
		  pr_id=NULLIF($14,''), pr_url=NULLIF($15,''), pr_number=NULLIF($16,0),
		  pr_repo=NULLIF($17,''), pr_branch=NULLIF($18,''), approval_id=NULLIF($19,''),
		  reviewer=NULLIF($20,''), decided_by=NULLIF($21,''), decided_at=$22,
		  decision_reason=NULLIF($23,''), decision_evidence_id=NULLIF($24,''),
		  decision_evidence=$25, failure_reason=NULLIF($26,''),
		  started_at=$27, proposed_at=$28, pr_opened_at=$29, closed_at=$30,
		  updated_at=now()
		WHERE id=$1`, p.ID, p.Status, p.Title, p.SummaryMD, nullableString(p.ProposalMD),
		nullableString(p.DiffPatch), jsonOrEmpty(p.FilesChanged), jsonOrEmpty(p.HarnessComponents),
		p.BenchmarkRunID, jsonOrNull(p.EvalSummary), p.RegressionSection, p.FailureCount, p.RunID,
		p.PRID, p.PRURL, p.PRNumber, p.PRRepo, p.PRBranch, p.ApprovalID, p.Reviewer,
		p.DecidedBy, p.DecidedAt, p.DecisionReason, p.DecisionEvidenceID, jsonOrNull(p.DecisionEvidence),
		p.FailureReason, p.StartedAt, p.ProposedAt, p.PROpenedAt, p.ClosedAt)
	if err != nil {
		return err
	}
	if ReleasesFailures(p.Status) {
		return s.ReleaseFailures(ctx, p.ID)
	}
	return nil
}

func (s *PostgresStore) GetProposal(ctx context.Context, id string) (Proposal, error) {
	row := s.pool.QueryRow(ctx, selectProposalBase+` WHERE id=$1`, id)
	return scanProposal(row)
}

func (s *PostgresStore) ListUnfinished(ctx context.Context, before time.Time) ([]Proposal, error) {
	rows, err := s.pool.Query(ctx, selectProposalBase+` WHERE (status IN ('queued','running') AND updated_at < $1)
		-- A comparison takes hours; one that is older belongs to a gateway that is gone.
		OR (status = 'evaluating' AND updated_at < NOW() - INTERVAL '13 hours')
		ORDER BY updated_at LIMIT 100`, before)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Proposal
	for rows.Next() {
		p, err := scanProposal(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *PostgresStore) ActiveProposal(ctx context.Context, factoryID, worker string) (Proposal, error) {
	row := s.pool.QueryRow(ctx, selectProposalBase+` WHERE factory_id=$1 AND worker_slug=$2
		AND status IN ('queued','running','evaluating','proposed','pr_opened') LIMIT 1`, factoryID, WorkerKey(worker))
	return scanProposal(row)
}

// buildProposalListQuery emits explicit SQL predicates instead of `($n = '' OR col = $n)`
// so PostgreSQL 18+ prepared statements keep index scans and skip the correlated cursor
// subquery when cursor is empty.
func buildProposalListQuery(factoryID, status, worker, cursor string, limit int) (string, []any) {
	var b strings.Builder
	b.Grow(256)
	b.WriteString(selectProposalBase)
	conds := make([]string, 0, 4)
	args := make([]any, 0, 5)
	if factoryID != "" {
		args = append(args, factoryID)
		conds = append(conds, fmt.Sprintf("factory_id=$%d", len(args)))
	}
	if status != "" {
		args = append(args, status)
		conds = append(conds, fmt.Sprintf("status=$%d", len(args)))
	}
	if worker != "" {
		args = append(args, worker)
		conds = append(conds, fmt.Sprintf("worker_slug=$%d", len(args)))
	}
	if cursor != "" {
		args = append(args, cursor)
		conds = append(conds, fmt.Sprintf("created_at < (SELECT created_at FROM improvement_proposals WHERE id=$%d)", len(args)))
	}
	if len(conds) > 0 {
		b.WriteString(" WHERE ")
		b.WriteString(strings.Join(conds, " AND "))
	}
	args = append(args, limit)
	fmt.Fprintf(&b, " ORDER BY created_at DESC, id ASC LIMIT $%d", len(args))
	return b.String(), args
}

func (s *PostgresStore) ListProposals(ctx context.Context, factoryID, status, worker, cursor string, limit int) ([]Proposal, string, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	query, args := buildProposalListQuery(factoryID, status, worker, cursor, limit)
	rows, err := s.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, "", err
	}
	defer rows.Close()
	out := []Proposal{}
	for rows.Next() {
		p, serr := scanProposal(rows)
		if serr != nil {
			return nil, "", serr
		}
		out = append(out, p)
	}
	next := ""
	if len(out) == limit {
		next = out[len(out)-1].ID
	}
	return out, next, rows.Err()
}

func (s *PostgresStore) ListFailures(ctx context.Context, proposalID string) ([]Failure, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT f.scorer_result_id, COALESCE(f.work_item_id,''), COALESCE(f.run_id,''),
		       COALESCE(f.worker_slug,'_task'), f.scorer_slug,
		       COALESCE(sr.classification,''), COALESCE(sr.score,0), COALESCE(sr.reasoning,''),
		       f.created_at, COALESCE(sr.completed_at, f.created_at)
		FROM improvement_failures f
		LEFT JOIN scorer_results sr ON sr.id = f.scorer_result_id
		WHERE f.proposal_id = $1 ORDER BY f.scorer_result_id`, proposalID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Failure{}
	for rows.Next() {
		var f Failure
		if err := rows.Scan(&f.ScorerResultID, &f.WorkItemID, &f.RunID, &f.WorkerSlug,
			&f.ScorerSlug, &f.Classification, &f.Score, &f.Reasoning, &f.CreatedAt, &f.CompletedAt); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

func (s *PostgresStore) ReleaseFailures(ctx context.Context, proposalID string) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM improvement_failures WHERE proposal_id = $1`, proposalID)
	return err
}

const selectProposalBase = `SELECT id, workspace_id, factory_id, worker_slug, target, mode, trigger,
	status, title, summary_md, COALESCE(proposal_md,''), COALESCE(diff_patch,''),
	files_changed, harness_components, COALESCE(benchmark_run_id,''), eval_summary,
	regression_section, failure_count, COALESCE(run_id,''), COALESCE(pr_id,''),
	COALESCE(pr_url,''), COALESCE(pr_number,0), COALESCE(pr_repo,''), COALESCE(pr_branch,''),
	COALESCE(approval_id,''), COALESCE(reviewer_type,''), COALESCE(reviewer,''),
	COALESCE(decided_by,''), decided_at, COALESCE(decision_reason,''),
	COALESCE(decision_evidence_id,''), decision_evidence, COALESCE(failure_reason,''),
	COALESCE(base_sha,''), created_by, created_at, started_at, proposed_at,
	pr_opened_at, closed_at, updated_at
	FROM improvement_proposals `

type rowScanner interface {
	Scan(...any) error
}

func insertProposal(ctx context.Context, tx pgx.Tx, p Proposal) error {
	_, err := tx.Exec(ctx, `INSERT INTO improvement_proposals (
		id, workspace_id, factory_id, worker_slug, target, mode, trigger, status,
		title, summary_md, proposal_md, diff_patch, files_changed, harness_components,
		benchmark_run_id, eval_summary, regression_section, failure_count, run_id,
		pr_id, pr_url, pr_number, pr_repo, pr_branch, approval_id, reviewer_type,
		reviewer, decided_by, decided_at, decision_reason, decision_evidence_id,
		decision_evidence, failure_reason, base_sha, created_by, created_at,
		started_at, proposed_at, pr_opened_at, closed_at, updated_at)
	VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,
	        $20,$21,$22,$23,$24,$25,$26,$27,$28,$29,$30,$31,$32,$33,$34,$35,$36,
	        $37,$38,$39,$40,$41)`,
		p.ID, p.WorkspaceID, p.FactoryID, WorkerKey(p.WorkerSlug), p.Target, p.Mode, p.Trigger, p.Status,
		p.Title, p.SummaryMD, nullableString(p.ProposalMD), nullableString(p.DiffPatch),
		jsonOrEmpty(p.FilesChanged), jsonOrEmpty(p.HarnessComponents), p.BenchmarkRunID,
		jsonOrNull(p.EvalSummary), p.RegressionSection, p.FailureCount, p.RunID,
		p.PRID, p.PRURL, p.PRNumber, p.PRRepo, p.PRBranch, p.ApprovalID, p.ReviewerType,
		p.Reviewer, p.DecidedBy, p.DecidedAt, p.DecisionReason, p.DecisionEvidenceID,
		jsonOrNull(p.DecisionEvidence), p.FailureReason, p.BaseSHA, p.CreatedBy, p.CreatedAt,
		p.StartedAt, p.ProposedAt, p.PROpenedAt, p.ClosedAt, p.UpdatedAt)
	return err
}

func scanProposal(row rowScanner) (Proposal, error) {
	var p Proposal
	var proposalMD, diffPatch, reviewType, reviewer, decidedBy, reason, evidenceID, failureReason, baseSHA *string
	var benchmarkRunID, runID, prID, prURL, prRepo, prBranch, approvalID *string
	var decidedAt, startedAt, proposedAt, prOpenedAt, closedAt *time.Time
	var files, harness []byte
	var evalSummary, decisionEvidence []byte
	if err := row.Scan(&p.ID, &p.WorkspaceID, &p.FactoryID, &p.WorkerSlug, &p.Target, &p.Mode, &p.Trigger,
		&p.Status, &p.Title, &p.SummaryMD, &proposalMD, &diffPatch, &files, &harness,
		&benchmarkRunID, &evalSummary, &p.RegressionSection, &p.FailureCount, &runID,
		&prID, &prURL, &p.PRNumber, &prRepo, &prBranch, &approvalID, &reviewType,
		&reviewer, &decidedBy, &decidedAt, &reason, &evidenceID, &decisionEvidence,
		&failureReason, &baseSHA, &p.CreatedBy, &p.CreatedAt, &startedAt, &proposedAt,
		&prOpenedAt, &closedAt, &p.UpdatedAt); err != nil {
		return Proposal{}, err
	}
	p.ProposalMD, p.DiffPatch = deref(proposalMD), deref(diffPatch)
	p.BenchmarkRunID, p.RunID = deref(benchmarkRunID), deref(runID)
	p.PRID, p.PRURL, p.PRRepo, p.PRBranch = deref(prID), deref(prURL), deref(prRepo), deref(prBranch)
	p.ApprovalID, p.ReviewerType, p.Reviewer = deref(approvalID), deref(reviewType), deref(reviewer)
	p.DecidedBy, p.DecisionReason, p.DecisionEvidenceID = deref(decidedBy), deref(reason), deref(evidenceID)
	p.FailureReason, p.BaseSHA = deref(failureReason), deref(baseSHA)
	p.DecidedAt, p.StartedAt, p.ProposedAt, p.PROpenedAt, p.ClosedAt = decidedAt, startedAt, proposedAt, prOpenedAt, closedAt
	_ = json.Unmarshal(files, &p.FilesChanged)
	_ = json.Unmarshal(harness, &p.HarnessComponents)
	if p.FilesChanged == nil {
		p.FilesChanged = []string{}
	}
	if p.HarnessComponents == nil {
		p.HarnessComponents = []HarnessComponent{}
	}
	if len(evalSummary) > 0 && string(evalSummary) != "null" {
		var e EvalSummary
		if json.Unmarshal(evalSummary, &e) == nil {
			p.EvalSummary = &e
		}
	}
	if len(decisionEvidence) > 0 && string(decisionEvidence) != "null" {
		_ = json.Unmarshal(decisionEvidence, &p.DecisionEvidence)
	}
	return p, nil
}

func nullableString(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func jsonOrEmpty[T any](v []T) []byte {
	if v == nil {
		v = []T{}
	}
	b, _ := json.Marshal(v)
	return b
}

func jsonOrNull(v any) any {
	if v == nil {
		return nil
	}
	b, err := json.Marshal(v)
	if err != nil || string(b) == "null" {
		return nil
	}
	return b
}
