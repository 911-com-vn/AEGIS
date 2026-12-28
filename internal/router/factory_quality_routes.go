package router

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log"
	"net"
	"net/http"
	"net/url"
	"strconv"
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

// fqScopedQuery builds explicit workspace-only or workspace+factory SQL so
// PostgreSQL prepared statements (plan_cache_mode=auto) never degrade from
// composite (workspace_id, factory_id, ts DESC) index scans into generic-plan
// Bitmap/Seq scans on execution #6+ (as happens with `($2 = '' OR factory_id = $2)`).
func fqScopedQuery(selectFrom, orderLimit, wsCol, fidCol, ws, filterFID string, extraArgs ...any) (string, []any) {
	if filterFID != "" {
		args := make([]any, 0, 2+len(extraArgs))
		args = append(args, ws, filterFID)
		args = append(args, extraArgs...)
		return selectFrom + " WHERE " + wsCol + " = $1 AND " + fidCol + " = $2 " + orderLimit, args
	}
	args := make([]any, 0, 1+len(extraArgs))
	args = append(args, ws)
	args = append(args, extraArgs...)
	ol := strings.ReplaceAll(orderLimit, "$3", "$2")
	return selectFrom + " WHERE " + wsCol + " = $1 " + ol, args
}

// validateWatcherWebhookURL enforces HTTPS-only and blocks loopback/RFC1918/link-local
// SSRF targets when configuring metrics_webhook_url (P0-1).
func validateWatcherWebhookURL(raw string) error {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil
	}
	u, err := url.Parse(s)
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return errors.New("watcher.invalid_webhook_url_https_required")
	}
	host := strings.ToLower(u.Hostname())
	if host == "localhost" || strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".internal") {
		return errors.New("watcher.webhook_url_ssrf_blocked")
	}
	if ip := net.ParseIP(host); ip != nil {
		if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified() {
			return errors.New("watcher.webhook_url_ssrf_blocked")
		}
	}
	return nil
}

// RegisterFactoryQualityRoutes mounts the hardened 6 Software Factory quality & governance endpoints.
func RegisterFactoryQualityRoutes(api fiber.Router, pool *pgxpool.Pool, ledger audit.Ledger) {
	if api == nil || pool == nil {
		return
	}

	requireWsRead := func(c fiber.Ctx) (auth.Principal, string, bool) {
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

	// P0-1: Reject KindAgent on governance/admin mutations and require human admin/operator.
	requireHumanAdmin := func(c fiber.Ctx) (auth.Principal, string, bool) {
		p, ws, ok := requireWsRead(c)
		if !ok {
			return auth.Principal{}, "", false
		}
		if p.Kind == auth.KindAgent {
			_ = c.Status(http.StatusForbidden).JSON(fiber.Map{"error": "agent_forbidden_on_governance_route"})
			return auth.Principal{}, "", false
		}
		if !authz.HasAdminFlag(p) {
			_ = c.Status(http.StatusForbidden).JSON(fiber.Map{"error": "admin_required"})
			return auth.Principal{}, "", false
		}
		return p, ws, true
	}

	// P0-4: Verify factory_id belongs to workspace_id when a specific factory is targeted.
	verifyFactoryOwnership := func(ctx context.Context, ws, fid string) (bool, error) {
		if fid == "" || fid == "default" {
			return true, nil
		}
		var exists int
		err := pool.QueryRow(ctx, `SELECT 1 FROM factories WHERE id = $1 AND workspace_id = $2`, fid, ws).Scan(&exists)
		if errors.Is(err, pgx.ErrNoRows) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		return true, nil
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

	internalErr := func(c fiber.Ctx, op string, err error) error {
		log.Printf("router/factory_quality: %s: %v", op, err)
		return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": "internal_error"})
	}

	// --- Mechanism 3: 10-Second PR Evidence Cards ---
	api.Get("/workspaces/:ws/factories/:fid/pr-cards", func(c fiber.Ctx) error {
		_, ws, ok := requireWsRead(c)
		if !ok {
			return nil
		}
		fid := strings.TrimSpace(c.Params("fid"))
		if owned, err := verifyFactoryOwnership(c.Context(), ws, fid); err != nil {
			return internalErr(c, "verify_factory", err)
		} else if !owned {
			return c.Status(http.StatusNotFound).JSON(fiber.Map{"error": "factory_not_found"})
		}
		filterFID := fid
		if filterFID == "default" {
			filterFID = ""
		}
		prCardsSQL, prCardsArgs := fqScopedQuery(`
			SELECT id, work_item_id, pr_number, repo, why_summary, proof_json,
			       review_score, review_rounds, reviewer_model, builder_model,
			       risk_level, risk_reasons_json, undo_plan, files_changed,
			       added_lines, deleted_lines, rendered_markdown, created_at
			FROM factory_pr_cards`,
			"ORDER BY created_at DESC LIMIT 50", "workspace_id", "factory_id", ws, filterFID)
		rows, err := pool.Query(c.Context(), prCardsSQL, prCardsArgs...)
		if err != nil {
			return internalErr(c, "list_pr_cards", err)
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
				return internalErr(c, "scan_pr_cards", err)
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
		if err := rows.Err(); err != nil {
			return internalErr(c, "rows_pr_cards", err)
		}
		return c.JSON(fiber.Map{"pr_cards": out})
	})

	api.Post("/workspaces/:ws/factories/:fid/pr-cards", func(c fiber.Ctx) error {
		p, ws, ok := requireHumanAdmin(c)
		if !ok {
			return nil
		}
		fid := strings.TrimSpace(c.Params("fid"))
		if owned, err := verifyFactoryOwnership(c.Context(), ws, fid); err != nil {
			return internalErr(c, "verify_factory", err)
		} else if !owned {
			return c.Status(http.StatusNotFound).JSON(fiber.Map{"error": "factory_not_found"})
		}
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
			return internalErr(c, "insert_pr_card", err)
		}
		emitAudit(c, ws, p.ID, "factory.pr_card.created", card.ID)
		return c.Status(http.StatusCreated).JSON(fiber.Map{
			"id": card.ID, "card": card, "rendered_markdown": md,
		})
	})

	// --- Mechanism 2: Tamper-Proof Risk Assessments ---
	api.Get("/workspaces/:ws/factories/:fid/risk-assessments", func(c fiber.Ctx) error {
		_, ws, ok := requireWsRead(c)
		if !ok {
			return nil
		}
		fid := strings.TrimSpace(c.Params("fid"))
		if owned, err := verifyFactoryOwnership(c.Context(), ws, fid); err != nil {
			return internalErr(c, "verify_factory", err)
		} else if !owned {
			return c.Status(http.StatusNotFound).JSON(fiber.Map{"error": "factory_not_found"})
		}
		filterFID := fid
		if filterFID == "default" {
			filterFID = ""
		}
		riskSQL, riskArgs := fqScopedQuery(`
			SELECT id, work_item_id, stage_run_id, pr_number, repo, risk_level, shadow_mode,
			       total_lines, added_lines, deleted_lines, deleted_test_lines, reasons_json,
			       evaluated_from_sha, created_at
			FROM factory_risk_assessments`,
			"ORDER BY created_at DESC LIMIT 50", "workspace_id", "factory_id", ws, filterFID)
		rows, err := pool.Query(c.Context(), riskSQL, riskArgs...)
		if err != nil {
			return internalErr(c, "list_risk_assessments", err)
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
				return internalErr(c, "scan_risk_assessments", err)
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
		if err := rows.Err(); err != nil {
			return internalErr(c, "rows_risk_assessments", err)
		}
		return c.JSON(fiber.Map{"assessments": items})
	})

	// --- Mechanism 5: 5-Metric Scoreboard (P1-1 + P1-2 fixed: real task_budget.spent_cents + factory_id + by_model) ---
	api.Get("/workspaces/:ws/factories/:fid/scoreboard", func(c fiber.Ctx) error {
		_, ws, ok := requireWsRead(c)
		if !ok {
			return nil
		}
		fid := strings.TrimSpace(c.Params("fid"))
		if owned, err := verifyFactoryOwnership(c.Context(), ws, fid); err != nil {
			return internalErr(c, "verify_factory", err)
		} else if !owned {
			return c.Status(http.StatusNotFound).JSON(fiber.Map{"error": "factory_not_found"})
		}
		filterFID := fid
		if filterFID == "default" {
			filterFID = ""
		}

		prLimit := 2000
		if raw := strings.TrimSpace(c.Query("limit")); raw != "" {
			if n, err := strconv.Atoi(raw); err == nil && n > 0 {
				if n > 5000 {
					n = 5000
				}
				prLimit = n
			}
		}

		// Batch all 5 Scoreboard reads into a single Postgres round-trip and cap
		// PR rows to avoid unbounded full-history scans.
		batch := &pgx.Batch{}
		batch.Queue(`
			SELECT human_review_hourly_usd, target_merged_rate_pct, max_touches_threshold
			FROM factory_scoreboard_settings WHERE workspace_id = $1`, ws)
		qWI, aWI := fqScopedQuery(`SELECT COUNT(*) FROM work_items`, "", "workspace_id", "factory_id", ws, filterFID)
		batch.Queue(qWI, aWI...)
		qSpend, aSpend := fqScopedQuery(`
			SELECT COALESCE(SUM(tb.spent_cents), 0)
			FROM task_budget tb
			JOIN work_items wi ON wi.budget_task_id = tb.task_id`, "", "wi.workspace_id", "wi.factory_id", ws, filterFID)
		batch.Queue(qSpend, aSpend...)
		qPR, aPR := fqScopedQuery(`
			SELECT id, COALESCE(title,''), COALESCE(head_branch,''), kickoff_at, merged_at,
			       COALESCE(human_touchpoints, 0), COALESCE(reverted_by_pr, ''), revert_detected_at
			FROM factory_pull_requests`, "ORDER BY opened_at DESC LIMIT $3", "workspace_id", "factory_id", ws, filterFID, prLimit)
		batch.Queue(qPR, aPR...)
		qMod, aMod := fqScopedQuery(`
			SELECT COALESCE(NULLIF(pc.builder_model, ''), 'unknown'),
			       COALESCE(tb.spent_cents, 0),
			       (fpr.merged_at IS NOT NULL)
			FROM factory_pr_cards pc
			LEFT JOIN work_items wi ON wi.id = pc.work_item_id
			LEFT JOIN task_budget tb ON tb.task_id = wi.budget_task_id
			LEFT JOIN factory_pull_requests fpr ON fpr.work_item_id = pc.work_item_id`,
			"ORDER BY pc.created_at DESC LIMIT 500", "pc.workspace_id", "pc.factory_id", ws, filterFID)
		batch.Queue(qMod, aMod...)

		br := pool.SendBatch(c.Context(), batch)
		defer br.Close()

		cfg := metrics.ScoreboardConfig{HumanReviewHourlyUSD: 120, TargetMergedRatePct: 50, MaxTouchesThreshold: 2.0}
		if err := br.QueryRow().Scan(&cfg.HumanReviewHourlyUSD, &cfg.TargetMergedRatePct, &cfg.MaxTouchesThreshold); err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return internalErr(c, "get_scoreboard_settings", err)
		}

		var totalStarted int
		if err := br.QueryRow().Scan(&totalStarted); err != nil {
			return internalErr(c, "count_work_items", err)
		}

		var totalSpendCents int64
		if err := br.QueryRow().Scan(&totalSpendCents); err != nil {
			return internalErr(c, "sum_task_budget", err)
		}

		prs := make([]metrics.PullRequest, 0)
		prRows, err := br.Query()
		if err != nil {
			return internalErr(c, "list_prs_scoreboard", err)
		}
		for prRows.Next() {
			var pr metrics.PullRequest
			if err := prRows.Scan(&pr.ID, &pr.Title, &pr.HeadBranch, &pr.KickoffAt, &pr.MergedAt,
				&pr.HumanTouchpoints, &pr.RevertedByPR, &pr.RevertDetectedAt); err != nil {
				prRows.Close()
				return internalErr(c, "scan_prs_scoreboard", err)
			}
			prs = append(prs, pr)
		}
		if err := prRows.Err(); err != nil {
			prRows.Close()
			return internalErr(c, "rows_prs_scoreboard", err)
		}
		prRows.Close()

		// P1-2: Populate per-model attempt samples from factory_pr_cards for Cheap Model Trap visibility.
		samples := make([]metrics.ModelAttemptSample, 0)
		mRows, err := br.Query()
		if err == nil {
			for mRows.Next() {
				var model string
				var spendCents int64
				var merged bool
				if err := mRows.Scan(&model, &spendCents, &merged); err == nil {
					samples = append(samples, metrics.ModelAttemptSample{
						Engine:             "factory",
						Model:              model,
						Merged:             merged,
						AISpendTenths:      spendCents * 10,
						HumanReviewMinutes: 15.0,
					})
				}
			}
			mRows.Close()
		}

		humanMinutes := float64(len(prs)) * 15.0
		score := metrics.ComputeScoreboard(metrics.ScoreboardInput{
			TotalStarted:       totalStarted,
			TotalAISpendTenths: totalSpendCents * 10,
			HumanReviewMinutes: humanMinutes,
			PRs:                prs,
			ModelSamples:       samples,
			Config:             cfg,
		})
		return c.JSON(fiber.Map{"scoreboard": score, "settings": cfg})
	})

	api.Put("/workspaces/:ws/factories/:fid/scoreboard/settings", func(c fiber.Ctx) error {
		p, ws, ok := requireHumanAdmin(c)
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
		if req.HumanReviewHourlyUSD <= 0 || req.HumanReviewHourlyUSD > 10000 {
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "invalid_human_review_hourly_usd"})
		}
		if req.TargetMergedRatePct <= 0 || req.TargetMergedRatePct > 100 {
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "invalid_target_merged_rate_pct"})
		}
		if req.MaxTouchesThreshold <= 0 || req.MaxTouchesThreshold > 100 {
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "invalid_max_touches_threshold"})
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
			return internalErr(c, "upsert_scoreboard_settings", err)
		}
		emitAudit(c, ws, p.ID, "factory.scoreboard.settings_updated", ws)
		return c.JSON(fiber.Map{"ok": true, "settings": req})
	})

	// --- Mechanism 5: Monthly 10-Job Private Model Race ---
	api.Get("/workspaces/:ws/factories/:fid/model-races", func(c fiber.Ctx) error {
		_, ws, ok := requireWsRead(c)
		if !ok {
			return nil
		}
		fid := strings.TrimSpace(c.Params("fid"))
		if owned, err := verifyFactoryOwnership(c.Context(), ws, fid); err != nil {
			return internalErr(c, "verify_factory", err)
		} else if !owned {
			return c.Status(http.StatusNotFound).JSON(fiber.Map{"error": "factory_not_found"})
		}
		filterFID := fid
		if filterFID == "default" {
			filterFID = ""
		}
		racesSQL, racesArgs := fqScopedQuery(`
			SELECT id, name, is_private, job_ids_json, candidates_json, status, winner_candidate, created_by, created_at, completed_at
			FROM factory_model_races`,
			"ORDER BY created_at DESC LIMIT 20", "workspace_id", "factory_id", ws, filterFID)
		rows, err := pool.Query(c.Context(), racesSQL, racesArgs...)
		if err != nil {
			return internalErr(c, "list_model_races", err)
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
				return internalErr(c, "scan_model_races", err)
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
		if err := rows.Err(); err != nil {
			return internalErr(c, "rows_model_races", err)
		}
		return c.JSON(fiber.Map{"races": races})
	})

	api.Post("/workspaces/:ws/factories/:fid/model-races", func(c fiber.Ctx) error {
		p, ws, ok := requireHumanAdmin(c)
		if !ok {
			return nil
		}
		fid := strings.TrimSpace(c.Params("fid"))
		if owned, err := verifyFactoryOwnership(c.Context(), ws, fid); err != nil {
			return internalErr(c, "verify_factory", err)
		} else if !owned {
			return c.Status(http.StatusNotFound).JSON(fiber.Map{"error": "factory_not_found"})
		}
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
			return internalErr(c, "insert_model_race", err)
		}
		emitAudit(c, ws, p.ID, "factory.model_race.created", raceID)
		return c.Status(http.StatusCreated).JSON(fiber.Map{
			"id": raceID, "name": req.Name, "is_private": true, "status": "queued",
			"job_ids": req.JobIDs, "candidates": req.Candidates,
		})
	})

	// P1-8: Record & rank outcomes for a private 10-Job model race.
	api.Post("/workspaces/:ws/factories/:fid/model-races/:raceId/results", func(c fiber.Ctx) error {
		p, ws, ok := requireHumanAdmin(c)
		if !ok {
			return nil
		}
		raceID := strings.TrimSpace(c.Params("raceId"))
		var candsRaw []byte
		if err := pool.QueryRow(c.Context(), `
			SELECT candidates_json FROM factory_model_races
			WHERE id = $1 AND workspace_id = $2`, raceID, ws).Scan(&candsRaw); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return c.Status(http.StatusNotFound).JSON(fiber.Map{"error": "model_race_not_found"})
			}
			return internalErr(c, "get_model_race", err)
		}
		var cands []eval.RaceCandidate
		_ = json.Unmarshal(candsRaw, &cands)

		var req struct {
			HumanHourlyUSD float64                          `json:"human_hourly_usd"`
			Outcomes       map[string][]eval.RaceJobOutcome `json:"outcomes"`
		}
		if err := c.Bind().Body(&req); err != nil {
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "invalid_json"})
		}
		standings, winner := eval.RankPrivateRace(cands, req.Outcomes, req.HumanHourlyUSD)

		tx, err := pool.Begin(c.Context())
		if err != nil {
			return internalErr(c, "begin_race_results_tx", err)
		}
		defer func() { _ = tx.Rollback(c.Context()) }()

		if _, err := tx.Exec(c.Context(), `DELETE FROM factory_model_race_runs WHERE race_id = $1 AND workspace_id = $2`, raceID, ws); err != nil {
			return internalErr(c, "clear_race_runs", err)
		}
		for _, s := range standings {
			detBytes, _ := json.Marshal(s.Details)
			if _, err := tx.Exec(c.Context(), `
				INSERT INTO factory_model_race_runs (
					id, race_id, workspace_id, candidate_label, engine, model,
					jobs_total, jobs_passed, total_ai_usd, human_review_usd,
					cost_per_pass_usd, avg_duration_ms, details_json
				) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13)`,
				fqNewID("rrun"), raceID, ws, s.CandidateLabel, s.Engine, s.Model,
				s.JobsTotal, s.JobsPassed, s.TotalAIUSD, s.HumanReviewUSD,
				s.CostPerPassUSD, s.AvgDurationMS, detBytes); err != nil {
				return internalErr(c, "insert_race_run", err)
			}
		}
		if _, err := tx.Exec(c.Context(), `
			UPDATE factory_model_races
			SET status = 'completed', winner_candidate = $1, completed_at = NOW()
			WHERE id = $2 AND workspace_id = $3`, winner, raceID, ws); err != nil {
			return internalErr(c, "complete_model_race", err)
		}
		if err := tx.Commit(c.Context()); err != nil {
			return internalErr(c, "commit_race_results", err)
		}
		emitAudit(c, ws, p.ID, "factory.model_race.ranked", raceID+":"+winner)
		return c.JSON(fiber.Map{"race_id": raceID, "winner_candidate": winner, "standings": standings})
	})

	api.Get("/workspaces/:ws/factories/:fid/model-races/:raceId", func(c fiber.Ctx) error {
		_, ws, ok := requireWsRead(c)
		if !ok {
			return nil
		}
		raceID := strings.TrimSpace(c.Params("raceId"))
		var name, status, winner string
		if err := pool.QueryRow(c.Context(), `
			SELECT name, status, winner_candidate FROM factory_model_races
			WHERE id = $1 AND workspace_id = $2`, raceID, ws).Scan(&name, &status, &winner); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return c.Status(http.StatusNotFound).JSON(fiber.Map{"error": "model_race_not_found"})
			}
			return internalErr(c, "get_model_race_detail", err)
		}
		rows, err := pool.Query(c.Context(), `
			SELECT candidate_label, engine, model, jobs_total, jobs_passed,
			       total_ai_usd, human_review_usd, cost_per_pass_usd, avg_duration_ms
			FROM factory_model_race_runs
			WHERE race_id = $1 AND workspace_id = $2
			ORDER BY cost_per_pass_usd ASC`, raceID, ws)
		if err != nil {
			return internalErr(c, "list_race_runs", err)
		}
		defer rows.Close()
		standings := make([]eval.RaceCandidateSummary, 0)
		for rows.Next() {
			var s eval.RaceCandidateSummary
			if err := rows.Scan(&s.CandidateLabel, &s.Engine, &s.Model, &s.JobsTotal, &s.JobsPassed,
				&s.TotalAIUSD, &s.HumanReviewUSD, &s.CostPerPassUSD, &s.AvgDurationMS); err != nil {
				return internalErr(c, "scan_race_runs", err)
			}
			if s.JobsTotal > 0 {
				s.PassRatePct = float64(s.JobsPassed) / float64(s.JobsTotal) * 100
			}
			standings = append(standings, s)
		}
		if err := rows.Err(); err != nil {
			return internalErr(c, "rows_race_runs", err)
		}
		return c.JSON(fiber.Map{"id": raceID, "name": name, "status": status, "winner_candidate": winner, "standings": standings})
	})

	// --- Mechanism 6: Post-Merge Watcher Policy (4-Step Autonomy Ladder) ---
	api.Get("/workspaces/:ws/factories/:fid/watcher-policy", func(c fiber.Ctx) error {
		_, ws, ok := requireWsRead(c)
		if !ok {
			return nil
		}
		fid := strings.TrimSpace(c.Params("fid"))
		if owned, err := verifyFactoryOwnership(c.Context(), ws, fid); err != nil {
			return internalErr(c, "verify_factory", err)
		} else if !owned {
			return c.Status(http.StatusNotFound).JSON(fiber.Map{"error": "factory_not_found"})
		}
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
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return internalErr(c, "get_watcher_policy", err)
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
		p, ws, ok := requireHumanAdmin(c)
		if !ok {
			return nil
		}
		fid := strings.TrimSpace(c.Params("fid"))
		if owned, err := verifyFactoryOwnership(c.Context(), ws, fid); err != nil {
			return internalErr(c, "verify_factory", err)
		} else if !owned {
			return c.Status(http.StatusNotFound).JSON(fiber.Map{"error": "factory_not_found"})
		}
		var req watcher.Policy
		if err := c.Bind().Body(&req); err != nil {
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "invalid_json"})
		}
		switch req.AutonomyLevel {
		case watcher.LevelWatch, watcher.LevelExplain, watcher.LevelSuggest, watcher.LevelAct:
		default:
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "invalid_autonomy_level"})
		}
		if req.WatchWindowHours == 0 {
			req.WatchWindowHours = 24
		}
		if req.WatchWindowHours < 1 || req.WatchWindowHours > 168 {
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "invalid_watch_window_hours"})
		}
		if req.PollIntervalMinutes == 0 {
			req.PollIntervalMinutes = 10
		}
		if req.PollIntervalMinutes < 1 || req.PollIntervalMinutes > 60 {
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "invalid_poll_interval_minutes"})
		}
		if err := validateWatcherWebhookURL(req.MetricsWebhookURL); err != nil {
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": err.Error()})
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
			strings.TrimSpace(req.MetricsWebhookURL), req.KillSwitchEnabled)
		if err != nil {
			return internalErr(c, "upsert_watcher_policy", err)
		}
		emitAudit(c, ws, p.ID, "factory.watcher_policy.updated", fid+":"+req.AutonomyLevel)
		return c.JSON(fiber.Map{"ok": true, "policy": req})
	})

	// --- Mechanism 6: Post-Merge Watches ---
	api.Get("/workspaces/:ws/factories/:fid/watches", func(c fiber.Ctx) error {
		_, ws, ok := requireWsRead(c)
		if !ok {
			return nil
		}
		fid := strings.TrimSpace(c.Params("fid"))
		if owned, err := verifyFactoryOwnership(c.Context(), ws, fid); err != nil {
			return internalErr(c, "verify_factory", err)
		} else if !owned {
			return c.Status(http.StatusNotFound).JSON(fiber.Map{"error": "factory_not_found"})
		}
		filterFID := fid
		if filterFID == "default" {
			filterFID = ""
		}
		watchesSQL, watchesArgs := fqScopedQuery(`
			SELECT id, work_item_id, repo, pr_number, merge_commit_sha, risk_level,
			       touched_paths_json, undo_plan, rollout_stage, status,
			       baseline_metrics, latest_metrics, anomaly_summary, explanation_text,
			       human_agreed, started_at, expires_at, closed_at
			FROM factory_post_merge_watches`,
			"ORDER BY started_at DESC LIMIT 50", "workspace_id", "factory_id", ws, filterFID)
		rows, err := pool.Query(c.Context(), watchesSQL, watchesArgs...)
		if err != nil {
			return internalErr(c, "list_watches", err)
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
				return internalErr(c, "scan_watches", err)
			}
			_ = json.Unmarshal(pathsRaw, &w.TouchedPaths)
			if w.TouchedPaths == nil {
				w.TouchedPaths = []string{}
			}
			_ = json.Unmarshal(baseRaw, &w.BaselineMetrics)
			_ = json.Unmarshal(latestRaw, &w.LatestMetrics)
			watches = append(watches, w)
		}
		if err := rows.Err(); err != nil {
			return internalErr(c, "rows_watches", err)
		}
		return c.JSON(fiber.Map{"watches": watches})
	})

	api.Post("/workspaces/:ws/factories/:fid/watches", func(c fiber.Ctx) error {
		p, ws, ok := requireHumanAdmin(c)
		if !ok {
			return nil
		}
		fid := strings.TrimSpace(c.Params("fid"))
		if owned, err := verifyFactoryOwnership(c.Context(), ws, fid); err != nil {
			return internalErr(c, "verify_factory", err)
		} else if !owned {
			return c.Status(http.StatusNotFound).JSON(fiber.Map{"error": "factory_not_found"})
		}
		var w watcher.Watch
		if err := c.Bind().Body(&w); err != nil {
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "invalid_json"})
		}
		if w.RiskLevel == "" {
			w.RiskLevel = "medium"
		}
		switch w.RiskLevel {
		case "low", "medium", "high":
		default:
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "invalid_risk_level"})
		}
		if w.RolloutStage == "" {
			w.RolloutStage = "1pct"
		}
		switch w.RolloutStage {
		case "1pct", "10pct", "100pct", "closed":
		default:
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "invalid_rollout_stage"})
		}
		w.ID = fqNewID("pmw")
		w.WorkspaceID = ws
		w.FactoryID = fid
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
			return internalErr(c, "insert_watch", err)
		}
		emitAudit(c, ws, p.ID, "factory.watch.started", w.ID)
		return c.Status(http.StatusCreated).JSON(fiber.Map{"id": w.ID, "watch": w})
	})

	api.Post("/workspaces/:ws/watches/:wid/sample", func(c fiber.Ctx) error {
		p, ws, ok := requireHumanAdmin(c)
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
			if errors.Is(err, pgx.ErrNoRows) {
				return c.Status(http.StatusNotFound).JSON(fiber.Map{"error": "watch_not_found"})
			}
			return internalErr(c, "get_watch_for_sample", err)
		}
		_ = json.Unmarshal(pathsRaw, &w.TouchedPaths)
		_ = json.Unmarshal(baseRaw, &w.BaselineMetrics)

		pol := watcher.Policy{WorkspaceID: ws, FactoryID: w.FactoryID, AutonomyLevel: watcher.LevelWatch}
		if err := pool.QueryRow(c.Context(), `
			SELECT autonomy_level, kill_switch_enabled FROM factory_watcher_policies
			WHERE workspace_id = $1 AND factory_id = $2`, ws, w.FactoryID).
			Scan(&pol.AutonomyLevel, &pol.KillSwitchEnabled); err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return internalErr(c, "get_policy_for_sample", err)
		}

		ev := watcher.EvaluateSample(pol, w, sample)
		latestBytes, _ := json.Marshal(sample)

		tx, err := pool.Begin(c.Context())
		if err != nil {
			return internalErr(c, "begin_sample_tx", err)
		}
		defer func() { _ = tx.Rollback(c.Context()) }()
		if _, err := tx.Exec(c.Context(), `
			INSERT INTO factory_watch_samples (watch_id, workspace_id, error_rate, latency_p95_ms, throughput_rpm, anomaly_detected)
			VALUES ($1,$2,$3,$4,$5,$6)`,
			wid, ws, sample.ErrorRate, sample.LatencyP95MS, sample.ThroughputRPM, ev.AnomalyDetected); err != nil {
			return internalErr(c, "insert_watch_sample", err)
		}
		if _, err := tx.Exec(c.Context(), `
			UPDATE factory_post_merge_watches
			SET latest_metrics = $1, status = $2, anomaly_summary = $3
			WHERE id = $4 AND workspace_id = $5`,
			latestBytes, ev.NextStatus, ev.AnomalySummary, wid, ws); err != nil {
			return internalErr(c, "update_watch_status", err)
		}
		if err := tx.Commit(c.Context()); err != nil {
			return internalErr(c, "commit_sample_tx", err)
		}

		if ev.ShouldAutoUndo {
			emitAudit(c, ws, p.ID, "factory.watch.auto_undo", wid)
		}
		return c.JSON(fiber.Map{"evaluation": ev, "sample": sample})
	})

	// P2-2: Idempotent feedback (AND human_agreed IS NULL inside transaction -> 409 already_rated).
	api.Post("/workspaces/:ws/watches/:wid/feedback", func(c fiber.Ctx) error {
		p, ws, ok := requireHumanAdmin(c)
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
		tx, err := pool.Begin(c.Context())
		if err != nil {
			return internalErr(c, "begin_feedback_tx", err)
		}
		defer func() { _ = tx.Rollback(c.Context()) }()

		var fid string
		var existingAgreed *bool
		if err := tx.QueryRow(c.Context(), `
			SELECT factory_id, human_agreed FROM factory_post_merge_watches
			WHERE id = $1 AND workspace_id = $2 FOR UPDATE`, wid, ws).Scan(&fid, &existingAgreed); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return c.Status(http.StatusNotFound).JSON(fiber.Map{"error": "watch_not_found"})
			}
			return internalErr(c, "lock_watch_feedback", err)
		}
		if existingAgreed != nil {
			return c.Status(http.StatusConflict).JSON(fiber.Map{"error": "already_rated"})
		}
		if _, err := tx.Exec(c.Context(), `
			UPDATE factory_post_merge_watches SET human_agreed = $1
			WHERE id = $2 AND workspace_id = $3 AND human_agreed IS NULL`, req.Agreed, wid, ws); err != nil {
			return internalErr(c, "update_watch_feedback", err)
		}
		inc := 0
		if req.Agreed {
			inc = 1
		}
		if _, err := tx.Exec(c.Context(), `
			INSERT INTO factory_watcher_policies (workspace_id, factory_id, explain_agreements, explain_total)
			VALUES ($1, $2, $3, 1)
			ON CONFLICT (workspace_id, factory_id) DO UPDATE SET
				explain_agreements = factory_watcher_policies.explain_agreements + $3,
				explain_total      = factory_watcher_policies.explain_total + 1,
				updated_at         = NOW()`, ws, fid, inc); err != nil {
			return internalErr(c, "increment_policy_feedback", err)
		}
		if err := tx.Commit(c.Context()); err != nil {
			return internalErr(c, "commit_feedback_tx", err)
		}
		emitAudit(c, ws, p.ID, "factory.watch.feedback", wid)
		return c.JSON(fiber.Map{"ok": true, "agreed": req.Agreed})
	})

	api.Post("/workspaces/:ws/watches/:wid/trigger-undo", func(c fiber.Ctx) error {
		p, ws, ok := requireHumanAdmin(c)
		if !ok {
			return nil
		}
		wid := strings.TrimSpace(c.Params("wid"))
		tag, err := pool.Exec(c.Context(), `
			UPDATE factory_post_merge_watches SET status = 'undo_executed', closed_at = NOW()
			WHERE id = $1 AND workspace_id = $2`, wid, ws)
		if err != nil {
			return internalErr(c, "trigger_undo", err)
		}
		if tag.RowsAffected() == 0 {
			return c.Status(http.StatusNotFound).JSON(fiber.Map{"error": "watch_not_found"})
		}
		emitAudit(c, ws, p.ID, "factory.watch.manual_undo", wid)
		return c.JSON(fiber.Map{"ok": true, "status": "undo_executed"})
	})
}
