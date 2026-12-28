package metrics

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/aegis/aegis/internal/factory/definition"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// PostgresSource loads F20 metrics inputs from the live database. All monetary
// values come exclusively from task_budget (R17/F20-D6).
type PostgresSource struct {
	pool *pgxpool.Pool
}

func NewPostgresSource(pool *pgxpool.Pool) *PostgresSource {
	return &PostgresSource{pool: pool}
}

// Config derives x-aegis.metrics and repository coverage from the active
// definition snapshot plus F19 webhook deliveries in a single batched RTT.
func (s *PostgresSource) Config(ctx context.Context, factoryID string) (Config, error) {
	var cfg Config
	if s.pool == nil {
		return cfg, nil
	}
	b := &pgx.Batch{}
	b.Queue(`
		SELECT d.files FROM factories f
		JOIN factory_definitions d ON d.id = f.definition_id
		WHERE f.id = $1`, factoryID)
	// F19-Δ1/D19.11 test deliveries are excluded from production coverage,
	// scoped to this factory (or workspace-level deliveries matching it).
	b.Queue(`
		SELECT DISTINCT payload->'repository'->>'full_name'
		FROM integration_deliveries
		WHERE source = 'github' AND signature_ok = TRUE AND is_test = FALSE
		  AND payload->'repository'->>'full_name' IS NOT NULL
		  AND (factory_id = $1 OR (factory_id IS NULL AND workspace_id = (SELECT workspace_id FROM factories WHERE id = $1)))`, factoryID)

	br := s.pool.SendBatch(ctx, b)
	defer br.Close()

	var files []byte
	if err := br.QueryRow().Scan(&files); err == nil {
		defFiles := parseDefinitionFiles(files)
		if tree, _ := definition.Parse(defFiles); tree != nil {
			for _, r := range tree.Factory.Repositories {
				if r.Owner != "" && r.Name != "" {
					cfg.Repos = append(cfg.Repos, r.Owner+"/"+r.Name)
				}
			}
			if m, ok := tree.Factory.XAegis["metrics"].(map[string]any); ok {
				switch v := m["platformHourlyRateUSD"].(type) {
				case float64:
					cfg.PlatformHourlyRateUSD = v
				case int64:
					cfg.PlatformHourlyRateUSD = float64(v)
				}
				if logins, ok := m["agentLogins"].([]any); ok {
					for _, l := range logins {
						if str, ok := l.(string); ok && str != "" {
							cfg.AgentLogins = append(cfg.AgentLogins, str)
						}
					}
				}
			}
		}
	}
	if rows, err := br.Query(); err == nil {
		for rows.Next() {
			var repo string
			if rows.Scan(&repo) == nil && repo != "" {
				cfg.ReposWithWebhook = append(cfg.ReposWithWebhook, repo)
			}
		}
		rows.Close()
	}
	return cfg, nil
}

// Load queries factory-scoped raw records for the UTC [from,to) window using
// 2 batched pgx.Batch round-trips (down from 12 sequential queries including
// 3 duplicate scans of work_items, benchmark_trials, and improvement_proposals).
func (s *PostgresSource) Load(ctx context.Context, factoryID string, from, to time.Time) (Data, error) {
	var d Data
	if s.pool == nil {
		return d, nil
	}

	// Batch 1: 7 independent factory-scoped reads in a single DB round-trip.
	b1 := &pgx.Batch{}
	// 1) work_items (F19-Δ1/D19.11 excludes mode="test" manual fires)
	b1.Queue(`
		SELECT id, COALESCE(budget_task_id, ''), created_at FROM work_items
		WHERE factory_id = $1
		  AND COALESCE((source_ref->>'is_test')::boolean, FALSE) = FALSE`, factoryID)
	// 2) benchmark_trials task IDs
	b1.Queue(`
		SELECT bt.task_budget_task_id FROM benchmark_trials bt
		JOIN benchmark_runs br ON br.id = bt.benchmark_run_id
		WHERE br.factory_id = $1 AND bt.task_budget_task_id IS NOT NULL`, factoryID)
	// 3) improvement_proposals (also yields "imp:"+id task IDs)
	b1.Queue(`
		SELECT id, status, mode, COALESCE(pr_url,''), created_at, pr_opened_at, decided_at, COALESCE(eval_summary::text,'')
		FROM improvement_proposals WHERE factory_id = $1`, factoryID)
	// 4) scorer_results (cost_tenths read into DTO only per R28)
	b1.Queue(`
		SELECT id, scorer_slug, COALESCE(run_id,''), passed, status, is_current, completed_at, cost_tenths
		FROM scorer_results sr
		WHERE sr.factory_id = $1 AND sr.completed_at >= $2 AND sr.completed_at < $3
		  AND (sr.work_item_id IS NULL OR NOT EXISTS (
		    SELECT 1 FROM work_items wi
		    WHERE wi.id = sr.work_item_id
		      AND COALESCE((wi.source_ref->>'is_test')::boolean, FALSE) = TRUE))`, factoryID, from, to)
	// 5) stage_runs
	b1.Queue(`
		SELECT sr.work_item_id, COALESCE(sr.task_id,'')
		FROM stage_runs sr JOIN work_items wi ON wi.id = sr.work_item_id
		WHERE wi.factory_id = $1
		  AND COALESCE((wi.source_ref->>'is_test')::boolean, FALSE) = FALSE`, factoryID)
	// 6) factory_pull_requests
	b1.Queue(`
		SELECT id, repo, number, url, COALESCE(title,''), COALESCE(author,''), author_type, state,
		       COALESCE(work_item_id,''), COALESCE(improvement_id,''), COALESCE(head_branch,''),
		       COALESCE(head_sha,''), COALESCE(merge_commit_sha,''), kickoff_at, opened_at,
		       first_review_at, first_human_review_at, merged_at, closed_at, last_activity_at,
		       human_touchpoints, COALESCE(reverted_by_pr,''), revert_detected_at
		FROM factory_pull_requests
		WHERE factory_id = $1
		   OR (factory_id IS NULL AND work_item_id IN (SELECT id FROM work_items WHERE factory_id = $1))`, factoryID)
	// 7) work_item_events
	b1.Queue(`
		SELECT wi.id, e.occurred_at, e.type, e.actor_type, COALESCE(e.actor_id,'')
		FROM work_item_events e JOIN work_items wi ON wi.id = e.work_item_id
		WHERE wi.factory_id = $1 AND e.occurred_at >= $2 AND e.occurred_at < $3`, factoryID, from, to)

	br1 := s.pool.SendBatch(ctx, b1)
	var taskIDs []string

	// Result 1: work_items
	if rows, err := br1.Query(); err == nil {
		for rows.Next() {
			var w WorkItem
			if rows.Scan(&w.ID, &w.BudgetTaskID, &w.CreatedAt) == nil {
				d.WorkItems = append(d.WorkItems, w)
				if w.BudgetTaskID != "" {
					taskIDs = append(taskIDs, w.BudgetTaskID, "scor:"+w.BudgetTaskID)
				}
			}
		}
		rows.Close()
	}
	// Result 2: benchmark_trials
	if rows, err := br1.Query(); err == nil {
		for rows.Next() {
			var id string
			if rows.Scan(&id) == nil {
				taskIDs = append(taskIDs, id)
				d.BenchmarkTaskIDs = append(d.BenchmarkTaskIDs, id)
			}
		}
		rows.Close()
	}
	// Result 3: improvement_proposals
	if rows, err := br1.Query(); err == nil {
		for rows.Next() {
			var p ImprovementProposal
			var evalRaw string
			if rows.Scan(&p.ID, &p.Status, &p.Mode, &p.PRURL, &p.CreatedAt, &p.PROpenedAt, &p.DecidedAt, &evalRaw) == nil {
				if strings.TrimSpace(evalRaw) != "" {
					var ev ImprovementEval
					if json.Unmarshal([]byte(evalRaw), &ev) == nil {
						p.EvalSummary = &ev
					}
				}
				d.ImprovementProposals = append(d.ImprovementProposals, p)
				taskIDs = append(taskIDs, "imp:"+p.ID)
			}
		}
		rows.Close()
	}
	// Result 4: scorer_results
	if rows, err := br1.Query(); err == nil {
		for rows.Next() {
			var r ScorerResult
			if rows.Scan(&r.ID, &r.ScorerSlug, &r.RunID, &r.Passed, &r.Status, &r.IsCurrent, &r.CompletedAt, &r.CostTenths) == nil {
				d.ScorerResults = append(d.ScorerResults, r)
			}
		}
		rows.Close()
	}
	// Result 5: stage_runs
	if rows, err := br1.Query(); err == nil {
		for rows.Next() {
			var st StageRunTask
			if rows.Scan(&st.WorkItemID, &st.TaskID) == nil {
				d.StageRuns = append(d.StageRuns, st)
			}
		}
		rows.Close()
	}
	// Result 6: factory_pull_requests
	if rows, err := br1.Query(); err == nil {
		for rows.Next() {
			var p PullRequest
			var reverted string
			if rows.Scan(&p.ID, &p.Repo, &p.Number, &p.URL, &p.Title, &p.Author, &p.AuthorType, &p.State,
				&p.WorkItemID, &p.ImprovementID, &p.HeadBranch, &p.HeadSHA, &p.MergeCommitSHA,
				&p.KickoffAt, &p.OpenedAt, &p.FirstReviewAt, &p.FirstHumanReviewAt, &p.MergedAt,
				&p.ClosedAt, &p.LastActivityAt, &p.HumanTouchpoints, &reverted, &p.RevertDetectedAt) == nil {
				if reverted != "" {
					p.RevertedByPR = reverted
				}
				d.PullRequests = append(d.PullRequests, p)
			}
		}
		rows.Close()
	}
	// Result 7: work_item_events
	if rows, err := br1.Query(); err == nil {
		for rows.Next() {
			var ev WorkItemEvent
			if rows.Scan(&ev.WorkItemID, &ev.OccurredAt, &ev.Type, &ev.ActorType, &ev.ActorID) == nil {
				d.WorkItemEvents = append(d.WorkItemEvents, ev)
			}
		}
		rows.Close()
	}
	_ = br1.Close()

	// Batch 2: dependent lookups (task_budget + factory_pr_events) in 1 RTT.
	prIndex := make(map[string]int, len(d.PullRequests))
	prIDs := make([]string, 0, len(d.PullRequests))
	for i := range d.PullRequests {
		prIndex[d.PullRequests[i].ID] = i
		prIDs = append(prIDs, d.PullRequests[i].ID)
	}
	b2 := &pgx.Batch{}
	wantBudget := len(taskIDs) > 0
	wantPREvents := len(prIDs) > 0
	if wantBudget {
		b2.Queue(`
			SELECT task_id, spent_cents, runtime_charge_cents, runtime_ms, updated_at
			FROM task_budget
			WHERE updated_at >= $1 AND updated_at < $2 AND task_id = ANY($3)`, from, to, taskIDs)
	}
	if wantPREvents {
		b2.Queue(`
			SELECT pr_id, dedupe_key, kind, COALESCE(actor,''), actor_type, occurred_at, payload
			FROM factory_pr_events
			WHERE pr_id = ANY($1)`, prIDs)
	}
	if b2.Len() > 0 {
		br2 := s.pool.SendBatch(ctx, b2)
		if wantBudget {
			if rows, err := br2.Query(); err == nil {
				for rows.Next() {
					var t TaskSpend
					if rows.Scan(&t.TaskID, &t.SpentTenths, &t.RuntimeChargeTenths, &t.RuntimeMS, &t.UpdatedAt) == nil {
						d.TaskSpend = append(d.TaskSpend, t)
					}
				}
				rows.Close()
			}
		}
		if wantPREvents {
			if rows, err := br2.Query(); err == nil {
				for rows.Next() {
					var prID string
					var ev PREvent
					var raw []byte
					if rows.Scan(&prID, &ev.DedupeKey, &ev.Kind, &ev.Actor, &ev.ActorType, &ev.OccurredAt, &raw) == nil {
						_ = json.Unmarshal(raw, &ev.Payload)
						if i, ok := prIndex[prID]; ok {
							d.PullRequests[i].Events = append(d.PullRequests[i].Events, ev)
						}
					}
				}
				rows.Close()
			}
		}
		_ = br2.Close()
	}
	return d, nil
}

// parseDefinitionFiles decodes factory_definitions.files (JSONB array per
// 0016_factories.sql) and falls back to an object {"files":[...]} wrapper.
func parseDefinitionFiles(raw []byte) []definition.File {
	if len(raw) == 0 {
		return nil
	}
	var arr []definition.File
	if err := json.Unmarshal(raw, &arr); err == nil {
		return arr
	}
	var wrapped struct {
		Files []definition.File `json:"files"`
	}
	if err := json.Unmarshal(raw, &wrapped); err == nil {
		return wrapped.Files
	}
	return nil
}
