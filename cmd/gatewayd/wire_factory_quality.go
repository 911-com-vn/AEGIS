package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"log"
	"strings"
	"time"

	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/factory/integration"
	"github.com/aegis/aegis/internal/factory/workitem"
	"github.com/aegis/aegis/internal/router"
	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5/pgxpool"
)

func fqGatewayID(prefix string) string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return prefix + "_" + hex.EncodeToString(b[:])
}

// registerFactoryQualityRoutes mounts the 6 Software Factory quality & governance
// endpoints and starts the background 24h post-merge watch expiry reconciler.
func registerFactoryQualityRoutes(api fiber.Router, pool *pgxpool.Pool, ledger audit.Ledger) {
	if api == nil || pool == nil {
		return
	}
	router.RegisterFactoryQualityRoutes(api, pool, ledger)
	go startPostMergeWatchReconciler(context.Background(), pool)
}

// newPostMergeWatcherHook wires MergeHandler.PostMergeWatcher (P1-7) so every
// merged PR automatically opens a 24-hour post-merge monitoring watch.
func newPostMergeWatcherHook(pool *pgxpool.Pool) func(ctx context.Context, in integration.MergeInput, workItemID string) {
	if pool == nil {
		return nil
	}
	return func(ctx context.Context, in integration.MergeInput, workItemID string) {
		if !in.Merged || in.WorkspaceID == "" {
			return
		}
		windowHours := 24
		_ = pool.QueryRow(ctx, `
			SELECT watch_window_hours FROM factory_watcher_policies
			WHERE workspace_id = $1 AND factory_id = $2`,
			in.WorkspaceID, in.FactoryID).Scan(&windowHours)
		if windowHours < 1 || windowHours > 168 {
			windowHours = 24
		}

		// Pull latest PR card risk_level & undo_plan if present.
		riskLevel := "medium"
		undoPlan := "git revert " + in.MergeCommitSHA
		_ = pool.QueryRow(ctx, `
			SELECT risk_level, undo_plan FROM factory_pr_cards
			WHERE workspace_id = $1 AND work_item_id = $2
			ORDER BY created_at DESC LIMIT 1`,
			in.WorkspaceID, workItemID).Scan(&riskLevel, &undoPlan)

		watchID := fqGatewayID("pmw")
		expiresAt := time.Now().UTC().Add(time.Duration(windowHours) * time.Hour)
		if _, err := pool.Exec(ctx, `
			INSERT INTO factory_post_merge_watches (
				id, workspace_id, factory_id, work_item_id, repo, pr_number,
				merge_commit_sha, risk_level, undo_plan, rollout_stage, status, expires_at
			) SELECT $1,$2,$3,$4,$5,$6,$7,$8,$9,'1pct','watching',$10
			-- GitHub's webhook and the publisher may both report the merge.
			WHERE NOT EXISTS (SELECT 1 FROM factory_post_merge_watches WHERE workspace_id = $2 AND repo = $5 AND pr_number = $6)`,
			watchID, in.WorkspaceID, in.FactoryID, workItemID, in.Repo, in.PRNumber,
			in.MergeCommitSHA, riskLevel, undoPlan, expiresAt); err != nil {
			log.Printf("gatewayd: post-merge watch insert failed wi=%s pr=%d: %v", workItemID, in.PRNumber, err)
		}
	}
}

// newSpendCapChecker wires Loop Brake #3 (P1-4) against task_budget.
func newSpendCapChecker(pool *pgxpool.Pool) func(ctx context.Context, wi workitem.WorkItem) (bool, error) {
	if pool == nil {
		return nil
	}
	return func(ctx context.Context, wi workitem.WorkItem) (bool, error) {
		if strings.TrimSpace(wi.BudgetTaskID) == "" {
			return false, nil
		}
		var limitCents, spentCents int64
		err := pool.QueryRow(ctx, `
			SELECT COALESCE(limit_cents, 0), COALESCE(spent_cents, 0)
			FROM task_budget WHERE task_id = $1`, wi.BudgetTaskID).Scan(&limitCents, &spentCents)
		if err != nil {
			return false, nil // fail-open if no budget row exists for task
		}
		return limitCents > 0 && spentCents >= limitCents, nil
	}
}

// newRiskAssessmentRecorder wires P1-6 so daemon-trusted _verify risk sorter
// results are persisted into factory_risk_assessments on stage completion.
func newRiskAssessmentRecorder(pool *pgxpool.Pool) func(ctx context.Context, wi workitem.WorkItem, sr workitem.StageRun, verify map[string]any) {
	if pool == nil {
		return nil
	}
	return func(ctx context.Context, wi workitem.WorkItem, sr workitem.StageRun, verify map[string]any) {
		level, _ := verify["risk_level"].(string)
		if level != "low" && level != "medium" && level != "high" {
			return
		}
		shadow := true
		if b, ok := verify["risk_shadow_mode"].(bool); ok {
			shadow = b
		}
		added, _ := verify["diff_added"].(int)
		deleted, _ := verify["diff_deleted"].(int)
		delTests, _ := verify["tests_lines_deleted"].(int)
		sha, _ := verify["base_sha"].(string)
		reasonsBytes, _ := json.Marshal(verify["risk_reasons"])
		if len(reasonsBytes) == 0 || string(reasonsBytes) == "null" {
			reasonsBytes = []byte("[]")
		}
		if _, err := pool.Exec(ctx, `
			INSERT INTO factory_risk_assessments (
				id, workspace_id, factory_id, work_item_id, stage_run_id,
				risk_level, shadow_mode, total_lines, added_lines, deleted_lines,
				deleted_test_lines, reasons_json, evaluated_from_sha
			) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13)`,
			fqGatewayID("rsk"), wi.WorkspaceID, wi.FactoryID, wi.ID, sr.ID,
			level, shadow, added+deleted, added, deleted, delTests, reasonsBytes, sha); err != nil {
			log.Printf("gatewayd: risk assessment insert failed wi=%s sr=%s: %v", wi.ID, sr.ID, err)
		}
	}
}

// startPostMergeWatchReconciler closes expired 24h clean watches and increments
// consecutive_clean_runs on factory_watcher_policies (P1-7).
func startPostMergeWatchReconciler(ctx context.Context, pool *pgxpool.Pool) {
	ticker := time.NewTicker(5 * time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			reconcileExpiredWatches(ctx, pool)
		}
	}
}

func reconcileExpiredWatches(ctx context.Context, pool *pgxpool.Pool) {
	bg, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	rows, err := pool.Query(bg, `
		UPDATE factory_post_merge_watches
		SET status = 'closed', rollout_stage = 'closed', closed_at = NOW()
		WHERE status = 'watching' AND expires_at <= NOW()
		RETURNING workspace_id, factory_id,
			-- Without a sample or a word from CI nobody knows whether it was clean.
			EXISTS (SELECT 1 FROM factory_watch_samples s WHERE s.watch_id = factory_post_merge_watches.id)
			OR EXISTS (SELECT 1 FROM factory_publications p WHERE p.work_item_id = factory_post_merge_watches.work_item_id AND p.aftermath = 'clean')`)
	if err != nil {
		return
	}
	defer rows.Close()
	for rows.Next() {
		var ws, fid string
		var known bool
		if err := rows.Scan(&ws, &fid, &known); err == nil && known {
			_, _ = pool.Exec(bg, `
				INSERT INTO factory_watcher_policies (workspace_id, factory_id, consecutive_clean_runs)
				VALUES ($1, $2, 1)
				ON CONFLICT (workspace_id, factory_id) DO UPDATE SET
					consecutive_clean_runs = factory_watcher_policies.consecutive_clean_runs + 1,
					updated_at = NOW()`, ws, fid)
		}
	}
}
