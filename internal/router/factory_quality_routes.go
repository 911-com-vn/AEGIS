package router

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/authz"
	"github.com/aegis/aegis/internal/factory/eval"
	"github.com/aegis/aegis/internal/factory/integration"
	"github.com/aegis/aegis/internal/factory/metrics"
	"github.com/aegis/aegis/internal/factory/watcher"
	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func fqNewID(prefix string) string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return prefix + "_" + hex.EncodeToString(b[:])
}

// RegisterFactoryQualityRoutes mounts the 6 Software Factory quality & governance endpoints:
//   - GET/POST /workspaces/:ws/factories/:fid/pr-cards (Mechanism 3: 10s PR Card + mandatory Undo)
//   - GET      /workspaces/:ws/factories/:fid/risk-assessments (Mechanism 2: Tamper-proof risk log)
//   - GET      /workspaces/:ws/factories/:fid/scoreboard & PUT .../scoreboard/settings (Mechanism 5)
//   - GET/POST /workspaces/:ws/factories/:fid/model-races (Mechanism 5: Monthly 10-Job Private Race)
//   - GET/PUT  /workspaces/:ws/factories/:fid/watcher-policy (Mechanism 6: 4-Step Autonomy Ladder)
//   - GET/POST /workspaces/:ws/factories/:fid/watches (Mechanism 6: 24h Post-Merge Watches)
//   - POST     /workspaces/:ws/watches/:wid/sample|feedback|trigger-undo (Mechanism 6 actions)
func RegisterFactoryQualityRoutes(api fiber.Router, pool *pgxpool.Pool, ledger audit.Ledger) {
	if api == nil || pool == nil {
		return
	}

	requireWs := func(c fiber.Ctx) (auth.Principal, string, bool) {
		p, ok := auth.PrincipalFrom(c)
		if !ok {
			_ = c.Status(http.StatusUnauthorized).JSON(fiber.Map{"error": "unauthorized"})
			return auth.Principal{}, "", false
		}
		ws := strings.TrimSpace(c.Params("ws"))
		if ws == "" || (!authz.HasAdminFlag(p) && !p.HasWorkspaceAccess(ws)) {
			_ = c.Status(http.StatusNotFound).JSON(fiber.Map{"error": "workspace_not_found"})
			return auth.Principal{}, "", false
		}
		return p, ws, true
	}

	emitAudit := func(c fiber.Ctx, ws, actorID, action, cmd string) {
		if ledger == nil {
			return
		}
		_, _ = ledger.Append(c.Context(), audit.Event{
			OccurredAt:  time.Now().UTC(),
			WorkspaceID: ws,
			PrincipalID: actorID,
			Action:      action,
			Command:     cmd,
			Outcome:     "ok",
		})
	}

	// --- Mechanism 3: 10-Second PR Evidence Cards ---
	api.Get("/workspaces/:ws/factories/:fid/pr-cards", func(c fiber.Ctx) error {
		_, ws, ok := requireWs(c)
		if !ok {
			return nil
		}
		fid := strings.TrimSpace(c.Params("fid"))
		rows, err := pool.Query(c.Context(), `
			SELECT id, work_item_id, pr_number, repo, why_summary, proof_json,
			       review_score, review_rounds, reviewer_model, builder_model,
			       risk_level, risk_reasons_json, undo_plan, files_changed,
			       added_lines, deleted_lines, rendered_markdown, created_at
			FROM factory_pr_cards
			WHERE workspace_id = $1 AND ($2 = '' OR factory_id = $2)
			ORDER BY created_at DESC LIMIT 50`, ws, fid)
		if err != nil {
			return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
		}
		defer rows.Close()
		out := make([]fiber.Map, 0)
		for rows.Next() {
			var id, wiID, repo, why, reviewer, builder, riskLevel, undo, md string
			var prNum, score, rounds, files, added, deleted int
			var proofRaw, reasonsRaw []byte
			var createdAt time.Time
			if err := rows.Scan(&id, &wiID, &prNum, &repo, &why, &proofRaw, &score, &rounds, &reviewer, &builder,
				&riskLevel, &reasonsRaw, &undo, &files, &added, &deleted, &md, &createdAt); err != nil {
				continue
			}
			var proof integration.PREvidenceProof
			_ = json.Unmarshal(proofRaw, &proof)
			var reasons []string
			_ = json.Unmarshal(reasonsRaw, &reasons)
			if reasons == nil {
				reasons = []string{}
			}
			out = append(out, fiber.Map{
				"id": id, "workspace_id": ws, "factory_id": fid, "work_item_id": wiID,
				"pr_number": prNum, "repo": repo, "why": why, "proof": proof,
				"review_score": score, "review_rounds": rounds,
				"reviewer_model": reviewer, "builder_model": builder,
				"risk_level": riskLevel, "risk_reasons": reasons, "undo_plan": undo,
				"files_changed": files, "added_lines": added, "deleted_lines": deleted,
				"rendered_markdown": md, "created_at": createdAt,
			})
		}
		return c.JSON(fiber.Map{"pr_cards": out})
	})

	api.Post("/workspaces/:ws/factories/:fid/pr-cards", func(c fiber.Ctx) error {
		p, ws, ok := requireWs(c)
		if !ok {
			return nil
		}
		fid := strings.TrimSpace(c.Params("fid"))
		var card integration.PREvidenceCard
		if err := c.Bind().Body(&card); err != nil {
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "invalid_json"})
		}
		card.WorkspaceID = ws
		card.FactoryID = fid
		if err := card.Validate(); err != nil {
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": err.Error()})
		}
		card.ID = fqNewID("prc")
		md := card.RenderMarkdown()
		proofBytes, _ := json.Marshal(card.Proof)
		reasons := card.RiskReasons
		if reasons == nil {
			reasons = []string{}
		}
		reasonsBytes, _ := json.Marshal(reasons)
		_, err := pool.Exec(c.Context(), `
			INSERT INTO factory_pr_cards (
				id, workspace_id, factory_id, work_item_id, pr_number, repo, why_summary,
				proof_json, review_score, review_rounds, reviewer_model, builder_model,
				risk_level, risk_reasons_json, undo_plan, files_changed, added_lines,
				deleted_lines, rendered_markdown
			) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19)`,
			card.ID, ws, fid, card.WorkItemID, card.PRNumber, card.Repo, card.Why,
			proofBytes, card.ReviewScore, card.ReviewRounds, card.ReviewerModel, card.BuilderModel,
			card.RiskLevel, reasonsBytes, card.UndoPlan, card.FilesChanged, card.AddedLines,
			card.DeletedLines, md)
		if err != nil {
			return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
		}
		emitAudit(c, ws, p.ID, "factory.pr_card.created", card.ID)
		return c.Status(http.StatusCreated).JSON(fiber.Map{
			"id": card.ID, "card": card, "rendered_markdown": md,
		})
	})

	// --- Mechanism 2: Tamper-Proof Risk Assessments ---
	api.Get("/workspaces/:ws/factories/:fid/risk-assessments", func(c fiber.Ctx) error {
		_, ws, ok := requireWs(c)
		if !ok {
			return nil
		}
		fid := strings.TrimSpace(c.Params("fid"))
		rows, err := pool.Query(c.Context(), `
			SELECT id, work_item_id, stage_run_id, pr_number, repo, risk_level, shadow_mode,
			       total_lines, added_lines, deleted_lines, deleted_test_lines, reasons_json,
			       evaluated_from_sha, created_at
			FROM factory_risk_assessments
			WHERE workspace_id = $1 AND ($2 = '' OR factory_id = $2)
			ORDER BY created_at DESC LIMIT 50`, ws, fid)
		if err != nil {
			return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
		}
		defer rows.Close()
		items := make([]fiber.Map, 0)
		for rows.Next() {
			var id, wiID, srID, repo, level, sha string
			var prNum, total, added, deleted, delTests int
			var shadow bool
			var reasonsRaw []byte
			var createdAt time.Time
			if err := rows.Scan(&id, &wiID, &srID, &prNum, &repo, &level, &shadow,
				&total, &added, &deleted, &delTests, &reasonsRaw, &sha, &createdAt); err != nil {
				continue
			}
			var reasons []string
			_ = json.Unmarshal(reasonsRaw, &reasons)
			if reasons == nil {
				reasons = []string{}
			}
			items = append(items, fiber.Map{
				"id": id, "work_item_id": wiID, "stage_run_id": srID, "pr_number": prNum,
				"repo": repo, "risk_level": level, "shadow_mode": shadow,
				"total_lines": total, "added_lines": added, "deleted_lines": deleted,
				"deleted_test_lines": delTests, "reasons": reasons,
				"evaluated_from_sha": sha, "created_at": createdAt,
			})
		}
		return c.JSON(fiber.Map{"assessments": items})
	})

	// --- Mechanism 5: 5-Metric Scoreboard ---
	api.Get("/workspaces/:ws/factories/:fid/scoreboard", func(c fiber.Ctx) error {
		_, ws, ok := requireWs(c)
		if !ok {
			return nil
		}
		cfg := metrics.ScoreboardConfig{HumanReviewHourlyUSD: 120, TargetMergedRatePct: 50, MaxTouchesThreshold: 2.0}
		_ = pool.QueryRow(c.Context(), `
			SELECT human_review_hourly_usd, target_merged_rate_pct, max_touches_threshold
			FROM factory_scoreboard_settings WHERE workspace_id = $1`, ws).
			Scan(&cfg.HumanReviewHourlyUSD, &cfg.TargetMergedRatePct, &cfg.MaxTouchesThreshold)

		var totalStarted int
		_ = pool.QueryRow(c.Context(), `SELECT COUNT(*) FROM work_items WHERE workspace_id = $1`, ws).Scan(&totalStarted)

		var totalSpendTenths int64
		_ = pool.QueryRow(c.Context(), `SELECT COALESCE(SUM(spent_tenths), 0) FROM task_budget WHERE workspace_id = $1`, ws).Scan(&totalSpendTenths)

		prs := make([]metrics.PullRequest, 0)
		prRows, err := pool.Query(c.Context(), `
			SELECT id, COALESCE(title,''), COALESCE(head_branch,''), kickoff_at, merged_at,
			       COALESCE(human_touchpoints, 0), COALESCE(reverted_by_pr, ''), revert_detected_at
			FROM factory_pull_requests WHERE workspace_id = $1`, ws)
		if err == nil {
			defer prRows.Close()
			for prRows.Next() {
				var pr metrics.PullRequest
				if err := prRows.Scan(&pr.ID, &pr.Title, &pr.HeadBranch, &pr.KickoffAt, &pr.MergedAt,
					&pr.HumanTouchpoints, &pr.RevertedByPR, &pr.RevertDetectedAt); err == nil {
					prs = append(prs, pr)
				}
			}
		}

		// Estimate 15 min human review per started PR/card when explicit timing not recorded.
		humanMinutes := float64(len(prs)) * 15.0
		score := metrics.ComputeScoreboard(metrics.ScoreboardInput{
			TotalStarted:       totalStarted,
			TotalAISpendTenths: totalSpendTenths,
			HumanReviewMinutes: humanMinutes,
			PRs:                prs,
			Config:             cfg,
		})
		return c.JSON(fiber.Map{"scoreboard": score, "settings": cfg})
	})

	api.Put("/workspaces/:ws/factories/:fid/scoreboard/settings", func(c fiber.Ctx) error {
		p, ws, ok := requireWs(c)
		if !ok {
			return nil
		}
		var req struct {
			HumanReviewHourlyUSD float64 `json:"human_review_hourly_usd"`
			TargetMergedRatePct  float64 `json:"target_merged_rate_pct"`
			MaxTouchesThreshold  float64 `json:"max_touches_threshold"`
		}
		if err := c.Bind().Body(&req); err != nil {
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "invalid_json"})
		}
		if req.HumanReviewHourlyUSD <= 0 {
			req.HumanReviewHourlyUSD = 120
		}
		if req.TargetMergedRatePct <= 0 {
			req.TargetMergedRatePct = 50
		}
		if req.MaxTouchesThreshold <= 0 {
			req.MaxTouchesThreshold = 2.0
		}
		_, err := pool.Exec(c.Context(), `
			INSERT INTO factory_scoreboard_settings (workspace_id, human_review_hourly_usd, target_merged_rate_pct, max_touches_threshold, updated_at)
			VALUES ($1, $2, $3, $4, NOW())
			ON CONFLICT (workspace_id) DO UPDATE SET
				human_review_hourly_usd = EXCLUDED.human_review_hourly_usd,
				target_merged_rate_pct  = EXCLUDED.target_merged_rate_pct,
				max_touches_threshold   = EXCLUDED.max_touches_threshold,
				updated_at              = NOW()`,
			ws, req.HumanReviewHourlyUSD, req.TargetMergedRatePct, req.MaxTouchesThreshold)
		if err != nil {
			return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
		}
		emitAudit(c, ws, p.ID, "factory.scoreboard.settings_updated", ws)
		return c.JSON(fiber.Map{"ok": true, "settings": req})
	})

	// --- Mechanism 5: Monthly 10-Job Private Model Race ---
	api.Get("/workspaces/:ws/factories/:fid/model-races", func(c fiber.Ctx) error {
		_, ws, ok := requireWs(c)
		if !ok {
			return nil
		}
		fid := strings.TrimSpace(c.Params("fid"))
		rows, err := pool.Query(c.Context(), `
			SELECT id, name, is_private, job_ids_json, candidates_json, status, winner_candidate, created_by, created_at, completed_at
			FROM factory_model_races
			WHERE workspace_id = $1 AND ($2 = '' OR factory_id = $2)
			ORDER BY created_at DESC LIMIT 20`, ws, fid)
		if err != nil {
			return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
		}
		defer rows.Close()
		races := make([]fiber.Map, 0)
		for rows.Next() {
			var id, name, status, winner, createdBy string
			var isPriv bool
			var jobsRaw, candsRaw []byte
			var createdAt time.Time
			var completedAt *time.Time
			if err := rows.Scan(&id, &name, &isPriv, &jobsRaw, &candsRaw, &status, &winner, &createdBy, &createdAt, &completedAt); err != nil {
				continue
			}
			var jobs []string
			var cands []eval.RaceCandidate
			_ = json.Unmarshal(jobsRaw, &jobs)
			_ = json.Unmarshal(candsRaw, &cands)
			races = append(races, fiber.Map{
				"id": id, "name": name, "is_private": isPriv, "job_ids": jobs,
				"candidates": cands, "status": status, "winner_candidate": winner,
				"created_by": createdBy, "created_at": createdAt, "completed_at": completedAt,
			})
		}
		return c.JSON(fiber.Map{"races": races})
	})

	api.Post("/workspaces/:ws/factories/:fid/model-races", func(c fiber.Ctx) error {
		p, ws, ok := requireWs(c)
		if !ok {
			return nil
		}
		fid := strings.TrimSpace(c.Params("fid"))
		var req struct {
			Name       string               `json:"name"`
			JobIDs     []string             `json:"job_ids"`
			Candidates []eval.RaceCandidate `json:"candidates"`
		}
		if err := c.Bind().Body(&req); err != nil {
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "invalid_json"})
		}
		if err := eval.ValidatePrivateRaceSpec(req.JobIDs, req.Candidates); err != nil {
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": err.Error()})
		}
		if strings.TrimSpace(req.Name) == "" {
			req.Name = "Monthly 10-Job Race " + time.Now().UTC().Format("2006-01")
		}
		raceID := fqNewID("race")
		jobsBytes, _ := json.Marshal(req.JobIDs)
		candsBytes, _ := json.Marshal(req.Candidates)
		_, err := pool.Exec(c.Context(), `
			INSERT INTO factory_model_races (id, workspace_id, factory_id, name, is_private, job_ids_json, candidates_json, status, created_by)
			VALUES ($1, $2, $3, $4, TRUE, $5, $6, 'queued', $7)`,
			raceID, ws, fid, req.Name, jobsBytes, candsBytes, p.ID)
		if err != nil {
			return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
		}
		emitAudit(c, ws, p.ID, "factory.model_race.created", raceID)
		return c.Status(http.StatusCreated).JSON(fiber.Map{
			"id": raceID, "name": req.Name, "is_private": true, "status": "queued",
			"job_ids": req.JobIDs, "candidates": req.Candidates,
		})
	})

	// --- Mechanism 6: Post-Merge Watcher Policy (4-Step Autonomy Ladder) ---
	api.Get("/workspaces/:ws/factories/:fid/watcher-policy", func(c fiber.Ctx) error {
		_, ws, ok := requireWs(c)
		if !ok {
			return nil
		}
		fid := strings.TrimSpace(c.Params("fid"))
		pol := watcher.Policy{
			WorkspaceID: ws, FactoryID: fid, AutonomyLevel: watcher.LevelWatch,
			WatchWindowHours: 24, PollIntervalMinutes: 10,
		}
		err := pool.QueryRow(c.Context(), `
			SELECT autonomy_level, watch_window_hours, poll_interval_minutes,
			       consecutive_clean_runs, explain_agreements, explain_total,
			       metrics_webhook_url, kill_switch_enabled
			FROM factory_watcher_policies
			WHERE workspace_id = $1 AND factory_id = $2`, ws, fid).
			Scan(&pol.AutonomyLevel, &pol.WatchWindowHours, &pol.PollIntervalMinutes,
				&pol.ConsecutiveCleanRuns, &pol.ExplainAgreements, &pol.ExplainTotal,
				&pol.MetricsWebhookURL, &pol.KillSwitchEnabled)
		if err != nil && err != pgx.ErrNoRows {
			return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
		}
		nextLvl, eligible, reason := watcher.CanPromoteToNextLevel(pol)
		return c.JSON(fiber.Map{
			"policy": pol,
			"promotion": fiber.Map{
				"next_level": nextLvl, "eligible": eligible, "reason": reason,
			},
		})
	})

	api.Put("/workspaces/:ws/factories/:fid/watcher-policy", func(c fiber.Ctx) error {
		p, ws, ok := requireWs(c)
		if !ok {
			return nil
		}
		fid := strings.TrimSpace(c.Params("fid"))
		var req watcher.Policy
		if err := c.Bind().Body(&req); err != nil {
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "invalid_json"})
		}
		switch req.AutonomyLevel {
		case watcher.LevelWatch, watcher.LevelExplain, watcher.LevelSuggest, watcher.LevelAct:
		default:
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "invalid_autonomy_level"})
		}
		if req.WatchWindowHours <= 0 {
			req.WatchWindowHours = 24
		}
		if req.PollIntervalMinutes <= 0 {
			req.PollIntervalMinutes = 10
		}
		_, err := pool.Exec(c.Context(), `
			INSERT INTO factory_watcher_policies (
				workspace_id, factory_id, autonomy_level, watch_window_hours,
				poll_interval_minutes, metrics_webhook_url, kill_switch_enabled, updated_at
			) VALUES ($1,$2,$3,$4,$5,$6,$7,NOW())
			ON CONFLICT (workspace_id, factory_id) DO UPDATE SET
				autonomy_level        = EXCLUDED.autonomy_level,
				watch_window_hours    = EXCLUDED.watch_window_hours,
				poll_interval_minutes = EXCLUDED.poll_interval_minutes,
				metrics_webhook_url   = EXCLUDED.metrics_webhook_url,
				kill_switch_enabled   = EXCLUDED.kill_switch_enabled,
				updated_at            = NOW()`,
			ws, fid, req.AutonomyLevel, req.WatchWindowHours, req.PollIntervalMinutes,
			req.MetricsWebhookURL, req.KillSwitchEnabled)
		if err != nil {
			return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
		}
		emitAudit(c, ws, p.ID, "factory.watcher_policy.updated", fid+":"+req.AutonomyLevel)
		return c.JSON(fiber.Map{"ok": true, "policy": req})
	})

	// --- Mechanism 6: Post-Merge Watches ---
	api.Get("/workspaces/:ws/factories/:fid/watches", func(c fiber.Ctx) error {
		_, ws, ok := requireWs(c)
		if !ok {
			return nil
		}
		fid := strings.TrimSpace(c.Params("fid"))
		rows, err := pool.Query(c.Context(), `
			SELECT id, work_item_id, repo, pr_number, merge_commit_sha, risk_level,
			       touched_paths_json, undo_plan, rollout_stage, status,
			       baseline_metrics, latest_metrics, anomaly_summary, explanation_text,
			       human_agreed, started_at, expires_at, closed_at
			FROM factory_post_merge_watches
			WHERE workspace_id = $1 AND ($2 = '' OR factory_id = $2)
			ORDER BY started_at DESC LIMIT 50`, ws, fid)
		if err != nil {
			return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
		}
		defer rows.Close()
		watches := make([]watcher.Watch, 0)
		for rows.Next() {
			var w watcher.Watch
			w.WorkspaceID = ws
			w.FactoryID = fid
			var pathsRaw, baseRaw, latestRaw []byte
			if err := rows.Scan(&w.ID, &w.WorkItemID, &w.Repo, &w.PRNumber, &w.MergeCommitSHA, &w.RiskLevel,
				&pathsRaw, &w.UndoPlan, &w.RolloutStage, &w.Status,
				&baseRaw, &latestRaw, &w.AnomalySummary, &w.ExplanationText,
				&w.HumanAgreed, &w.StartedAt, &w.ExpiresAt, &w.ClosedAt); err != nil {
				continue
			}
			_ = json.Unmarshal(pathsRaw, &w.TouchedPaths)
			if w.TouchedPaths == nil {
				w.TouchedPaths = []string{}
			}
			_ = json.Unmarshal(baseRaw, &w.BaselineMetrics)
			_ = json.Unmarshal(latestRaw, &w.LatestMetrics)
			watches = append(watches, w)
		}
		return c.JSON(fiber.Map{"watches": watches})
	})

	api.Post("/workspaces/:ws/factories/:fid/watches", func(c fiber.Ctx) error {
		p, ws, ok := requireWs(c)
		if !ok {
			return nil
		}
		fid := strings.TrimSpace(c.Params("fid"))
		var w watcher.Watch
		if err := c.Bind().Body(&w); err != nil {
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "invalid_json"})
		}
		w.ID = fqNewID("pmw")
		w.WorkspaceID = ws
		w.FactoryID = fid
		if w.RiskLevel == "" {
			w.RiskLevel = "medium"
		}
		if w.RolloutStage == "" {
			w.RolloutStage = "1pct"
		}
		w.Status = "watching"
		if w.TouchedPaths == nil {
			w.TouchedPaths = []string{}
		}
		pathsBytes, _ := json.Marshal(w.TouchedPaths)
		baseBytes, _ := json.Marshal(w.BaselineMetrics)
		_, err := pool.Exec(c.Context(), `
			INSERT INTO factory_post_merge_watches (
				id, workspace_id, factory_id, work_item_id, repo, pr_number, merge_commit_sha,
				risk_level, touched_paths_json, undo_plan, rollout_stage, status, baseline_metrics
			) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,'watching',$12)`,
			w.ID, ws, fid, w.WorkItemID, w.Repo, w.PRNumber, w.MergeCommitSHA,
			w.RiskLevel, pathsBytes, w.UndoPlan, w.RolloutStage, baseBytes)
		if err != nil {
			return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
		}
		emitAudit(c, ws, p.ID, "factory.watch.started", w.ID)
		return c.Status(http.StatusCreated).JSON(fiber.Map{"id": w.ID, "watch": w})
	})

	api.Post("/workspaces/:ws/watches/:wid/sample", func(c fiber.Ctx) error {
		p, ws, ok := requireWs(c)
		if !ok {
			return nil
		}
		wid := strings.TrimSpace(c.Params("wid"))
		var sample watcher.MetricSnapshot
		if err := c.Bind().Body(&sample); err != nil {
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "invalid_json"})
		}
		var w watcher.Watch
		var pathsRaw, baseRaw []byte
		err := pool.QueryRow(c.Context(), `
			SELECT id, factory_id, risk_level, touched_paths_json, baseline_metrics
			FROM factory_post_merge_watches WHERE id = $1 AND workspace_id = $2`, wid, ws).
			Scan(&w.ID, &w.FactoryID, &w.RiskLevel, &pathsRaw, &baseRaw)
		if err != nil {
			return c.Status(http.StatusNotFound).JSON(fiber.Map{"error": "watch_not_found"})
		}
		_ = json.Unmarshal(pathsRaw, &w.TouchedPaths)
		_ = json.Unmarshal(baseRaw, &w.BaselineMetrics)

		pol := watcher.Policy{WorkspaceID: ws, FactoryID: w.FactoryID, AutonomyLevel: watcher.LevelWatch}
		_ = pool.QueryRow(c.Context(), `
			SELECT autonomy_level, kill_switch_enabled FROM factory_watcher_policies
			WHERE workspace_id = $1 AND factory_id = $2`, ws, w.FactoryID).
			Scan(&pol.AutonomyLevel, &pol.KillSwitchEnabled)

		ev := watcher.EvaluateSample(pol, w, sample)
		latestBytes, _ := json.Marshal(sample)
		_, _ = pool.Exec(c.Context(), `
			INSERT INTO factory_watch_samples (watch_id, workspace_id, error_rate, latency_p95_ms, throughput_rpm, anomaly_detected)
			VALUES ($1,$2,$3,$4,$5,$6)`,
			wid, ws, sample.ErrorRate, sample.LatencyP95MS, sample.ThroughputRPM, ev.AnomalyDetected)
		_, _ = pool.Exec(c.Context(), `
			UPDATE factory_post_merge_watches
			SET latest_metrics = $1, status = $2, anomaly_summary = $3
			WHERE id = $4 AND workspace_id = $5`,
			latestBytes, ev.NextStatus, ev.AnomalySummary, wid, ws)

		if ev.ShouldAutoUndo {
			emitAudit(c, ws, p.ID, "factory.watch.auto_undo", wid)
		}
		return c.JSON(fiber.Map{"evaluation": ev, "sample": sample})
	})

	api.Post("/workspaces/:ws/watches/:wid/feedback", func(c fiber.Ctx) error {
		p, ws, ok := requireWs(c)
		if !ok {
			return nil
		}
		wid := strings.TrimSpace(c.Params("wid"))
		var req struct {
			Agreed bool `json:"agreed"`
		}
		if err := c.Bind().Body(&req); err != nil {
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "invalid_json"})
		}
		var fid string
		if err := pool.QueryRow(c.Context(), `
			UPDATE factory_post_merge_watches SET human_agreed = $1
			WHERE id = $2 AND workspace_id = $3 RETURNING factory_id`,
			req.Agreed, wid, ws).Scan(&fid); err != nil {
			return c.Status(http.StatusNotFound).JSON(fiber.Map{"error": "watch_not_found"})
		}
		inc := 0
		if req.Agreed {
			inc = 1
		}
		_, _ = pool.Exec(c.Context(), `
			INSERT INTO factory_watcher_policies (workspace_id, factory_id, explain_agreements, explain_total)
			VALUES ($1, $2, $3, 1)
			ON CONFLICT (workspace_id, factory_id) DO UPDATE SET
				explain_agreements = factory_watcher_policies.explain_agreements + $3,
				explain_total      = factory_watcher_policies.explain_total + 1,
				updated_at         = NOW()`, ws, fid, inc)
		emitAudit(c, ws, p.ID, "factory.watch.feedback", wid)
		return c.JSON(fiber.Map{"ok": true, "agreed": req.Agreed})
	})

	api.Post("/workspaces/:ws/watches/:wid/trigger-undo", func(c fiber.Ctx) error {
		p, ws, ok := requireWs(c)
		if !ok {
			return nil
		}
		wid := strings.TrimSpace(c.Params("wid"))
		tag, err := pool.Exec(c.Context(), `
			UPDATE factory_post_merge_watches SET status = 'undo_executed', closed_at = NOW()
			WHERE id = $1 AND workspace_id = $2`, wid, ws)
		if err != nil || tag.RowsAffected() == 0 {
			return c.Status(http.StatusNotFound).JSON(fiber.Map{"error": "watch_not_found"})
		}
		emitAudit(c, ws, p.ID, "factory.watch.manual_undo", wid)
		return c.JSON(fiber.Map{"ok": true, "status": "undo_executed"})
	})
}
