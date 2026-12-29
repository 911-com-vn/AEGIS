// Package router - F18 Scorers + Benchmarks routes (design §6.1–§6.6).
// Mounted on /api/v1 behind bearer + audit middlewares (R1), workspace-scoped
// (404 on no access), DTO allowlist (never leaks secrets or budget keys).
package router

import (
	"context"
	"errors"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/factory/definition"
	"github.com/aegis/aegis/internal/factory/eval"
	"github.com/aegis/aegis/internal/factory/worker"
	"github.com/gofiber/fiber/v3"
)

// EvalDeps wires the F18 service to F15 factories/snapshots and the eval store.
type EvalDeps struct {
	Store   eval.Store
	Service *eval.Service
	Factory workerFactoryStore // GetFactory + Snapshot (F15 PostgresStore satisfies it)
	Env     []string           // judge/budget env; defaults to os.Environ()
	// F17-Δ1: outbound Egress Broker trace timeline. Optional; when nil and
	// AEGIS_PG_DSN is set, a Postgres-backed store is created on registration.
	BrokerTraces worker.BrokerTraceStore
	// RunWorkspace resolves a run_id to its owning workspace for scope checks.
	// Falls back to BrokerTraces.(worker.RunWorkspaceLookup) when nil.
	RunWorkspace func(ctx context.Context, runID string) (string, error)
	// RunContext resolves a run_id to its owning factory/workspace and terminal
	// state for manual rescore binding (F18-F3).
	RunContext func(ctx context.Context, runID string) (eval.RunContext, error)
}

// RegisterEvalRoutes mounts the 5 canonical + 3 optional F18 endpoints plus
// the F17-Δ1 broker-traces timeline. A nil app/idp/deps leaves routes unmounted
// so gateways without F18 keep working.
func RegisterEvalRoutes(g fiber.Router, ledger audit.Ledger, deps EvalDeps) {
	if g == nil || deps.Factory == nil {
		return
	}
	h := factoryHandler

	if deps.Store != nil && deps.Service != nil {
		g.Get("/factories/:id/scorers", h(func(c fiber.Ctx) error { return f18ListScorers(c, deps) }))
		g.Get("/scorers/:slug/results", h(func(c fiber.Ctx) error { return f18ListResults(c, deps) }))
		g.Get("/factories/:id/benchmarks", h(func(c fiber.Ctx) error { return f18ListBenchmarks(c, deps) }))
		g.Post("/factories/:id/benchmarks/:suite/runs", h(func(c fiber.Ctx) error { return f18LaunchRun(c, deps, ledger) }))
		g.Get("/benchmarks/runs/:id", h(func(c fiber.Ctx) error { return f18GetRun(c, deps) }))
		g.Get("/benchmarks/compare", h(func(c fiber.Ctx) error { return f18CompareRuns(c, deps) }))

		// Optional B4/B7 routes.
		g.Post("/scorers/:slug/results", h(func(c fiber.Ctx) error { return f18ManualResult(c, deps) }))
		g.Post("/benchmarks/runs/:id/cancel", h(func(c fiber.Ctx) error { return f18CancelRun(c, deps, ledger) }))
		g.Post("/factories/:id/benchmarks/:suite/tasks/promote", h(func(c fiber.Ctx) error { return f18PromoteTask(c, deps, ledger) }))
	}

	if deps.BrokerTraces == nil {
		if st, err := worker.NewPostgresBrokerTraceStoreFromEnv(); err == nil {
			deps.BrokerTraces = st
		}
	}
	if deps.BrokerTraces != nil {
		g.Get("/runs/:id/broker-traces", h(func(c fiber.Ctx) error { return f17BrokerTraces(c, deps, ledger) }))
	}
}

// f17BrokerTraces returns the Egress Broker outbound call timeline for one run.
// Bearer auth + audit middleware apply (R1); cross-workspace runs return 404.
func f17BrokerTraces(c fiber.Ctx, deps EvalDeps, ledger audit.Ledger) error {
	p, err := factoryPrincipal(c)
	if err != nil {
		return err
	}
	runID := strings.TrimSpace(c.Params("id"))
	if runID == "" || len(runID) > 200 {
		return f18Err(http.StatusNotFound, "run_not_found", "run not found")
	}
	workspaceID := ""
	if deps.RunWorkspace != nil {
		workspaceID, err = deps.RunWorkspace(c.Context(), runID)
	} else if lookup, ok := deps.BrokerTraces.(worker.RunWorkspaceLookup); ok {
		workspaceID, err = lookup.LookupRunWorkspace(c.Context(), runID)
	}
	if err != nil || workspaceID == "" || !p.HasWorkspaceAccess(workspaceID) {
		return f18Err(http.StatusNotFound, "run_not_found", "run not found")
	}
	c.Locals("audit.workspace_id", workspaceID)
	items, err := deps.BrokerTraces.ListByRun(c.Context(), workspaceID, runID)
	if err != nil {
		return f18Err(http.StatusInternalServerError, "broker_trace_store_error", "failed to read broker traces")
	}
	if items == nil {
		items = []worker.BrokerCallTrace{}
	}
	if ledger != nil {
		_, _ = ledger.Append(c.Context(), audit.Event{
			WorkspaceID: workspaceID, PrincipalID: p.ID,
			Action: "broker.traces.listed", Outcome: "ok", TaskID: "run:" + runID,
		})
	}
	return c.JSON(fiber.Map{
		"run_id":       runID,
		"workspace_id": workspaceID,
		"items":        items,
	})
}

func f18Err(status int, code, msg string) error {
	return factoryHTTPError{status: status, code: code}
}

func f18JSONErr(err error) error {
	switch {
	case errors.Is(err, eval.ErrNotFound):
		return f18Err(http.StatusNotFound, "benchmark_run_not_found", "resource not found")
	case errors.Is(err, eval.ErrRunNotTerminal):
		return f18Err(http.StatusConflict, eval.ErrCodeRunNotTerminal, "run is not terminal")
	case errors.Is(err, eval.ErrJudgeUnresolved):
		return f18Err(http.StatusUnprocessableEntity, eval.ErrCodeJudgeUnresolved, "judge route unresolved")
	case errors.Is(err, eval.ErrBenchmarkNotCancellable):
		return f18Err(http.StatusConflict, eval.ErrCodeBenchmarkNotCancellable, "benchmark run is terminal")
	case errors.Is(err, eval.ErrBudgetRequired):
		return f18Err(http.StatusUnprocessableEntity, eval.ErrCodeBudgetRequired, "budget_usd is required")
	case errors.Is(err, eval.ErrInvalidRequest):
		return f18Err(http.StatusUnprocessableEntity, "invalid_request", strings.TrimPrefix(err.Error(), "invalid_request: "))
	case errors.Is(err, eval.ErrEvalUnavailable):
		return f18Err(http.StatusServiceUnavailable, "eval_unavailable", "evaluation backend unavailable")
	default:
		return err
	}
}

func f18LoadFactory(c fiber.Ctx, deps EvalDeps, id string, p auth.Principal) (definition.Factory, error) {
	f, err := deps.Factory.GetFactory(c.Context(), id)
	if err != nil || !p.HasWorkspaceAccess(f.WorkspaceID) {
		return definition.Factory{}, f18Err(http.StatusNotFound, "factory_not_found", "factory not found")
	}
	c.Locals("audit.workspace_id", f.WorkspaceID)
	return f, nil
}

func f18Compile(c fiber.Ctx, deps EvalDeps, f definition.Factory, fdefID string) (*eval.CompiledDefinition, error) {
	if fdefID == "" {
		fdefID = f.DefinitionID
	}
	if fdefID == "" {
		return nil, f18Err(http.StatusConflict, "definition_not_active", "factory has no active definition")
	}
	snap, err := deps.Factory.Snapshot(c.Context(), fdefID)
	if err != nil || snap.FactoryID != f.ID {
		return nil, f18Err(http.StatusNotFound, "definition_not_found", "definition snapshot not found")
	}
	if snap.ID == "" {
		snap.ID = fdefID
	}
	env := deps.Env
	if env == nil {
		env = os.Environ()
	}
	def, diags := eval.ValidateSnapshotWithEnv(snap, definition.Options{WorkspaceID: f.WorkspaceID, Stored: true}, env)
	if def == nil {
		first := ""
		for _, d := range diags {
			if d.Severity == definition.SeverityError {
				first = d.Code
				break
			}
		}
		if first == "" {
			first = "definition_invalid"
		}
		return nil, f18Err(http.StatusUnprocessableEntity, first, "definition failed spec validation")
	}
	return def, nil
}

func f18ScorerDTO(sc *eval.CompiledScorer, st *eval.ScorerStats) fiber.Map {
	targetWorkers := []string{}
	targetStages := []string{}
	if sc.ScopeMode != "" {
		targetWorkers = append(targetWorkers, sc.Workers...)
		targetStages = append(targetStages, sc.Stages...)
	} else {
		targetWorkers, targetStages = sc.Workers, sc.Stages
	}
	if targetWorkers == nil {
		targetWorkers = []string{}
	}
	if targetStages == nil {
		targetStages = []string{}
	}
	labels := make([]fiber.Map, 0, len(sc.Labels))
	for _, l := range sc.Labels {
		labels = append(labels, fiber.Map{"value": l.Value, "score": l.Score, "description": l.Description})
	}
	model := sc.Model
	if model == "" && sc.ResolvedJudge.Model != "" {
		model = sc.ResolvedJudge.Model
	}
	d := fiber.Map{
		"slug": sc.Slug, "name": sc.Name, "description": sc.Description,
		"target": fiber.Map{"kind": sc.TargetKind, "stages": targetStages, "workers": targetWorkers},
		"output": sc.Output, "labels": labels, "passing_score": sc.PassingScore,
		"sampling_rate": sc.SamplingRate, "model": model,
		"rubric_sha256": sc.SHA256, "enabled": sc.Enabled,
		"judge": fiber.Map{
			"provider": sc.ResolvedJudge.Provider, "model": sc.ResolvedJudge.Model,
			"route": sc.ResolvedJudge.Route, "resolved": sc.JudgeResolved,
		},
	}
	if sc.Evaluator == "deterministic" {
		d["evaluator"] = "deterministic"
	}
	if st != nil {
		d["stats_24h"] = st
	}
	return d
}

// GET /api/v1/factories/{id}/scorers (§6.1)
func f18ListScorers(c fiber.Ctx, deps EvalDeps) error {
	p, err := factoryPrincipal(c)
	if err != nil {
		return err
	}
	f, err := f18LoadFactory(c, deps, c.Params("id"), p)
	if err != nil {
		return err
	}
	def, err := f18Compile(c, deps, f, strings.TrimSpace(c.Query("definition_snapshot_id")))
	if err != nil {
		return err
	}
	includeStats := strings.EqualFold(c.Query("include_stats"), "true")
	now := time.Now().UTC()
	items := make([]fiber.Map, 0, len(def.Scorers))
	for _, slug := range eval.SortedSlugs(def.Scorers) {
		var st *eval.ScorerStats
		if includeStats {
			s, serr := deps.Store.Stats24h(c.Context(), f.ID, slug, now)
			if serr == nil {
				st = &s
			}
		}
		items = append(items, f18ScorerDTO(def.Scorers[slug], st))
	}
	return c.JSON(fiber.Map{
		"factory_id": f.ID, "definition_snapshot_id": def.SnapshotID,
		"items": items, "next_cursor": nil,
	})
}

func f18ResultDTO(r eval.ScorerResult) fiber.Map {
	d := fiber.Map{
		"id": r.ID, "factory_id": r.FactoryID, "scorer_slug": r.ScorerSlug,
		"scorer_name": r.ScorerName, "target_kind": r.TargetKind,
		"worker_slug": nilIfEmpty(r.WorkerSlug), "stage": nilIfEmpty(r.Stage),
		"stage_run_id": nilIfEmpty(r.StageRunID), "work_item_id": nilIfEmpty(r.WorkItemID),
		"run_id": nilIfEmpty(r.RunID), "trial_id": nilIfEmpty(r.TrialID),
		"status": r.Status, "classification": nilIfEmpty(r.Classification),
		"score": r.Score, "passed": r.Passed, "reasoning": nilIfEmpty(r.Reasoning),
		"judge": fiber.Map{
			"provider": nilIfEmpty(r.JudgeProvider), "model": nilIfEmpty(r.JudgeModel),
			"route": nilIfEmpty(r.JudgeRoute),
		},
		"cost": fiber.Map{
			"input_tokens": r.InputTokens, "output_tokens": r.OutputTokens, "tenths": r.CostTenths,
		},
		"trigger": r.Trigger, "sampled": r.Sampled, "attempt": r.Attempt,
		"is_current":   r.IsCurrent,
		"created_at":   r.CreatedAt.UTC().Format(time.RFC3339),
		"completed_at": nilIfTime(r.CompletedAt),
	}
	if r.Status == eval.ScorerUnknown {
		d["error_code"] = nilIfEmpty(r.ErrorCode)
		d["error_message"] = nilIfEmpty(r.ErrorMessage)
	}
	if r.BudgetError != "" {
		d["budget_error"] = r.BudgetError
	}
	return d
}

func nilIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func nilIfTime(t *time.Time) any {
	if t == nil {
		return nil
	}
	return t.UTC().Format(time.RFC3339)
}

// GET /api/v1/scorers/{slug}/results (§6.2)
func f18ListResults(c fiber.Ctx, deps EvalDeps) error {
	p, err := factoryPrincipal(c)
	if err != nil {
		return err
	}
	factoryID := strings.TrimSpace(c.Query("factory_id"))
	if factoryID == "" {
		return f18Err(http.StatusBadRequest, "factory_id_required", "factory_id is required")
	}
	f, err := f18LoadFactory(c, deps, factoryID, p)
	if err != nil {
		return err
	}
	slug := c.Params("slug")
	def, err := f18Compile(c, deps, f, strings.TrimSpace(c.Query("definition_snapshot_id")))
	if err != nil {
		return err
	}
	if _, ok := def.Scorers[slug]; !ok && slug != eval.CorrectnessScorer {
		return f18Err(http.StatusNotFound, "scorer_not_found", "scorer not found")
	}
	filter := eval.ScorerResultFilter{
		FactoryID: f.ID, RunID: c.Query("run_id"), WorkItemID: c.Query("work_item_id"),
		WorkerSlug: c.Query("worker_slug"), Stage: c.Query("stage"), TrialID: c.Query("trial_id"),
		Status: c.Query("status"), Trigger: c.Query("trigger"),
		Limit: f18ClampLimit(c.Query("limit"), 50, 200), Cursor: c.Query("cursor"),
	}
	cur := true
	if raw := c.Query("current"); raw != "" {
		if b, perr := strconv.ParseBool(raw); perr == nil {
			cur = b
		}
	}
	filter.Current = &cur
	if raw := c.Query("passed"); raw != "" {
		if b, perr := strconv.ParseBool(raw); perr == nil {
			filter.Passed = &b
		}
	}
	filter.Since, filter.Until = f18ParseTime(c.Query("since")), f18ParseTime(c.Query("until"))
	rows, err := deps.Store.ListScorerResults(c.Context(), filter)
	if err != nil {
		return err
	}
	items := make([]fiber.Map, 0, len(rows))
	var next any
	for _, r := range rows {
		items = append(items, f18ResultDTO(r))
	}
	if len(rows) == filter.Limit && filter.Limit > 0 {
		next = rows[len(rows)-1].ID
	}
	return c.JSON(fiber.Map{"items": items, "next_cursor": next})
}

func f18ClampLimit(raw string, def, max int) int {
	if raw == "" {
		return def
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 1 {
		return def
	}
	if n > max {
		return max
	}
	return n
}

func f18ParseTime(raw string) *time.Time {
	if raw == "" {
		return nil
	}
	t, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return nil
	}
	u := t.UTC()
	return &u
}

// GET /api/v1/factories/{id}/benchmarks (§6.3)
func f18ListBenchmarks(c fiber.Ctx, deps EvalDeps) error {
	p, err := factoryPrincipal(c)
	if err != nil {
		return err
	}
	f, err := f18LoadFactory(c, deps, c.Params("id"), p)
	if err != nil {
		return err
	}
	snapID := strings.TrimSpace(c.Query("definition_snapshot_id"))
	def, err := f18Compile(c, deps, f, snapID)
	if err != nil {
		return err
	}
	runs, err := deps.Store.ListBenchmarkRuns(c.Context(), f.ID, 20)
	if err != nil {
		return err
	}
	latest := make(map[string]fiber.Map, len(runs))
	runItems := make([]fiber.Map, 0, len(runs))
	for _, r := range runs {
		d := fiber.Map{
			"id": r.ID, "suite_slug": r.SuiteSlug, "status": r.Status,
			"created_at": r.CreatedAt.UTC().Format(time.RFC3339),
		}
		runItems = append(runItems, d)
		if _, ok := latest[r.SuiteSlug]; !ok {
			latest[r.SuiteSlug] = d
		}
	}
	items := make([]fiber.Map, 0, len(def.Suites))
	for _, slug := range eval.SortedSlugs(def.Suites) {
		s := def.Suites[slug]
		taskSlugs := make([]string, 0, len(s.Tasks))
		for _, t := range s.Tasks {
			taskSlugs = append(taskSlugs, t.Slug)
		}
		cfgNames := make([]string, 0, len(s.Configurations))
		for _, cfg := range s.Configurations {
			cfgNames = append(cfgNames, cfg.Name)
		}
		target := fiber.Map{"kind": s.TargetKind}
		if s.TargetRef != "" {
			if s.TargetKind == eval.TargetWorker {
				target["worker"] = s.TargetRef
			} else {
				target["stage"] = s.TargetRef
			}
		}
		items = append(items, fiber.Map{
			"slug": s.Slug, "name": s.Name, "target": target,
			"task_count": len(s.Tasks), "tasks": taskSlugs,
			"configurations": cfgNames, "correctness_scorer": s.CorrectnessScorer,
			"latest_run": latest[s.Slug], "practice_clone": s.PracticeClone,
		})
	}
	return c.JSON(fiber.Map{
		"factory_id": f.ID, "definition_snapshot_id": def.SnapshotID,
		"items": items, "runs": runItems, "next_cursor": nil,
	})
}

// POST /api/v1/factories/{id}/benchmarks/{suite}/runs (§6.4)
func f18LaunchRun(c fiber.Ctx, deps EvalDeps, ledger audit.Ledger) error {
	p, err := factoryPrincipal(c)
	if err != nil {
		return err
	}
	f, err := f18LoadFactory(c, deps, c.Params("id"), p)
	if err != nil {
		return err
	}
	var req struct {
		DefinitionSnapshotID          string   `json:"definition_snapshot_id"`
		Configurations                []string `json:"configurations"`
		Scorers                       []string `json:"scorers"`
		Repetitions                   int      `json:"repetitions"`
		MaxParallel                   int      `json:"max_parallel"`
		BudgetUSD                     *float64 `json:"budget_usd"`
		JudgeBudgetUSD                *float64 `json:"judge_budget_usd"`
		IdempotencyKey                string   `json:"idempotency_key"`
		CandidateDefinitionSnapshotID string   `json:"candidate_definition_snapshot_id"`
		ProposalID                    string   `json:"proposal_id"`
	}
	if err := wiDecode(c, &req); err != nil {
		return f18Err(http.StatusBadRequest, "bad_request", "invalid JSON body")
	}
	key := strings.TrimSpace(c.Get("Idempotency-Key"))
	if key != "" && req.IdempotencyKey != "" && key != req.IdempotencyKey {
		return f18Err(http.StatusBadRequest, "idempotency_conflict", "Idempotency-Key header and body differ")
	}
	if key == "" {
		key = req.IdempotencyKey
	}
	snapID := req.DefinitionSnapshotID
	if snapID == "" {
		snapID = f.DefinitionID
	}
	def, err := f18Compile(c, deps, f, snapID)
	if err != nil {
		return err
	}
	suiteSlug := c.Params("suite")
	if _, ok := def.Suites[suiteSlug]; !ok {
		return f18Err(http.StatusNotFound, "suite_not_found", "benchmark suite not found")
	}
	run, _, replay, err := deps.Service.LaunchRun(c.Context(), eval.LaunchInput{
		WorkspaceID: f.WorkspaceID, FactoryID: f.ID, DefinitionSnapshotID: def.SnapshotID,
		SuiteSlug: suiteSlug, Configurations: req.Configurations, Scorers: req.Scorers,
		Repetitions: req.Repetitions, MaxParallel: req.MaxParallel,
		BudgetUSD: req.BudgetUSD, JudgeBudgetUSD: req.JudgeBudgetUSD,
		IdempotencyKey: key, CreatedBy: p.ID,
		CandidateDefinitionSnapshotID: req.CandidateDefinitionSnapshotID, ProposalID: req.ProposalID,
	})
	if err != nil {
		return f18JSONErr(err)
	}
	if !replay && ledger != nil {
		_, _ = ledger.Append(c.Context(), audit.Event{
			OccurredAt: time.Now().UTC(), WorkspaceID: f.WorkspaceID,
			TaskID: "brun:" + run.ID, PrincipalID: p.ID,
			Action: "benchmark.run.launched", Outcome: "queued",
		})
	}
	body := fiber.Map{
		"id": run.ID, "suite_slug": run.SuiteSlug, "status": run.Status,
		"trials_total": run.TrialsTotal, "params": run.Params,
		"budget_usd": run.BudgetUSD, "judge_budget_usd": run.JudgeBudgetUSD,
		"created_at": run.CreatedAt.UTC().Format(time.RFC3339),
	}
	status := http.StatusAccepted
	if replay {
		status = http.StatusOK
		body["idempotent_replay"] = true
	} else {
		c.Set("Location", "/api/v1/benchmarks/runs/"+run.ID)
	}
	return c.Status(status).JSON(body)
}

// GET /api/v1/benchmarks/runs/{id} (§6.5)
func f18GetRun(c fiber.Ctx, deps EvalDeps) error {
	p, err := factoryPrincipal(c)
	if err != nil {
		return err
	}
	run, err := deps.Store.GetBenchmarkRun(c.Context(), c.Params("id"))
	if err != nil || !p.HasWorkspaceAccess(run.WorkspaceID) {
		return f18Err(http.StatusNotFound, "benchmark_run_not_found", "benchmark run not found")
	}
	c.Locals("audit.workspace_id", run.WorkspaceID)
	rep, err := deps.Service.GetReport(c.Context(), run.ID)
	if err != nil {
		return f18JSONErr(err)
	}
	return c.JSON(rep)
}

// GET /api/v1/benchmarks/compare?baseline=<id>&candidate=<id> (AG-20)
func f18CompareRuns(c fiber.Ctx, deps EvalDeps) error {
	p, err := factoryPrincipal(c)
	if err != nil {
		return err
	}
	baseID := strings.TrimSpace(c.Query("baseline"))
	candID := strings.TrimSpace(c.Query("candidate"))
	if baseID == "" || candID == "" {
		return f18Err(http.StatusBadRequest, "baseline_and_candidate_required", "baseline and candidate query params are required")
	}
	baseRun, err := deps.Store.GetBenchmarkRun(c.Context(), baseID)
	if err != nil || !p.HasWorkspaceAccess(baseRun.WorkspaceID) {
		return f18Err(http.StatusNotFound, "benchmark_run_not_found", "baseline benchmark run not found")
	}
	candRun, err := deps.Store.GetBenchmarkRun(c.Context(), candID)
	if err != nil || !p.HasWorkspaceAccess(candRun.WorkspaceID) {
		return f18Err(http.StatusNotFound, "benchmark_run_not_found", "candidate benchmark run not found")
	}
	if baseRun.WorkspaceID != candRun.WorkspaceID {
		return f18Err(http.StatusNotFound, "benchmark_run_not_found", "benchmark runs belong to different workspaces")
	}
	c.Locals("audit.workspace_id", baseRun.WorkspaceID)
	baseRep, err := deps.Service.GetReport(c.Context(), baseRun.ID)
	if err != nil {
		return f18JSONErr(err)
	}
	candRep, err := deps.Service.GetReport(c.Context(), candRun.ID)
	if err != nil {
		return f18JSONErr(err)
	}
	cmp, cmpErr := eval.CompareReports(baseRep, candRep)
	if errors.Is(cmpErr, eval.ErrFingerprintMismatch) {
		return c.Status(http.StatusConflict).JSON(fiber.Map{
			"error":      "environment_fingerprint_mismatch",
			"comparison": cmp,
		})
	}
	if cmpErr != nil {
		return f18JSONErr(cmpErr)
	}
	return c.JSON(cmp)
}

// POST /api/v1/scorers/{slug}/results (B4 manual result)
func f18ManualResult(c fiber.Ctx, deps EvalDeps) error {
	p, err := factoryPrincipal(c)
	if err != nil {
		return err
	}
	var req struct {
		FactoryID            string         `json:"factory_id"`
		RunID                string         `json:"run_id"`
		DefinitionSnapshotID string         `json:"definition_snapshot_id"`
		State                string         `json:"state"`
		OutputText           string         `json:"output_text"`
		OutputJSON           map[string]any `json:"output_json"`
	}
	if err := wiDecode(c, &req); err != nil {
		return f18Err(http.StatusBadRequest, "bad_request", "invalid JSON body")
	}
	if req.FactoryID == "" {
		return f18Err(http.StatusBadRequest, "factory_id_required", "factory_id is required")
	}
	if strings.TrimSpace(req.RunID) == "" {
		return f18Err(http.StatusBadRequest, "run_id_required", "run_id is required")
	}
	f, err := f18LoadFactory(c, deps, req.FactoryID, p)
	if err != nil {
		return err
	}
	snapID := req.DefinitionSnapshotID
	if snapID == "" {
		snapID = f.DefinitionID
	}
	def, err := f18Compile(c, deps, f, snapID)
	if err != nil {
		return err
	}
	slug := c.Params("slug")
	if _, ok := def.Scorers[slug]; !ok {
		return f18Err(http.StatusNotFound, "scorer_not_found", "scorer not found")
	}
	// F18-F3: bind run_id strictly to req.factory_id + caller workspace + terminal state.
	// Never trust caller-supplied state/output when the run does not belong to this factory.
	if deps.RunContext == nil {
		return f18Err(http.StatusNotFound, "run_not_found", "run not found")
	}
	rc, rerr := deps.RunContext(c.Context(), req.RunID)
	if rerr != nil || rc.FactoryID != f.ID || rc.WorkspaceID != f.WorkspaceID || !p.HasWorkspaceAccess(rc.WorkspaceID) {
		return f18Err(http.StatusNotFound, "run_not_found", "run not found")
	}
	if !eval.IsTerminalRunState(rc.State) {
		return f18Err(http.StatusConflict, eval.ErrCodeRunNotTerminal, "run is not terminal")
	}
	created, err := deps.Service.ManualResult(c.Context(), eval.ManualInput{
		WorkspaceID: f.WorkspaceID, FactoryID: f.ID, DefinitionSnapshotID: def.SnapshotID,
		ScorerSlug: slug, RunID: rc.RunID, WorkItemID: rc.WorkItemID,
		StageRunID: rc.StageRunID, Stage: rc.Stage, WorkerSlug: rc.WorkerSlug,
		State: rc.State, OutputText: rc.OutputText, OutputJSON: rc.OutputJSON,
		CreatedBy: p.ID,
	})
	if err != nil {
		return f18JSONErr(err)
	}
	return c.Status(http.StatusAccepted).JSON(fiber.Map{"scorer_result_id": created.ID, "status": created.Status})
}

// POST /api/v1/benchmarks/runs/{id}/cancel (B4)
func f18CancelRun(c fiber.Ctx, deps EvalDeps, ledger audit.Ledger) error {
	p, err := factoryPrincipal(c)
	if err != nil {
		return err
	}
	run, err := deps.Store.GetBenchmarkRun(c.Context(), c.Params("id"))
	if err != nil || !p.HasWorkspaceAccess(run.WorkspaceID) {
		return f18Err(http.StatusNotFound, "benchmark_run_not_found", "benchmark run not found")
	}
	c.Locals("audit.workspace_id", run.WorkspaceID)
	out, err := deps.Service.CancelRun(c.Context(), run.ID)
	if err != nil {
		return f18JSONErr(err)
	}
	if ledger != nil {
		_, _ = ledger.Append(c.Context(), audit.Event{
			OccurredAt: time.Now().UTC(), WorkspaceID: run.WorkspaceID,
			TaskID: "brun:" + run.ID, PrincipalID: p.ID,
			Action: "benchmark.run.cancelled", Outcome: "cancelled",
		})
	}
	return c.JSON(fiber.Map{"id": out.ID, "status": out.Status})
}

// POST /api/v1/factories/{id}/benchmarks/{suite}/tasks/promote (B7, human-only)
func f18PromoteTask(c fiber.Ctx, deps EvalDeps, ledger audit.Ledger) error {
	p, err := factoryRequireHuman(c)
	if err != nil {
		return err
	}
	f, err := f18LoadFactory(c, deps, c.Params("id"), p)
	if err != nil {
		return err
	}
	snapID := strings.TrimSpace(c.Query("definition_snapshot_id"))
	if _, err := f18Compile(c, deps, f, snapID); err != nil {
		return err
	}
	var req struct {
		WorkItemID       string `json:"work_item_id"`
		RunID            string `json:"run_id"`
		ScorerResultID   string `json:"scorer_result_id"`
		TaskSlug         string `json:"task_slug"`
		Title            string `json:"title"`
		CommitSHA        string `json:"commit_sha"`
		Trace            string `json:"trace"`
		RepoRef          any    `json:"repo_ref"`
		StartingRepoRefs []any  `json:"starting_repo_refs"`
	}
	if err := wiDecode(c, &req); err != nil {
		return f18Err(http.StatusBadRequest, "bad_request", "invalid JSON body")
	}
	out, err := deps.Service.PromoteTask(c.Context(), eval.PromoteInput{
		WorkspaceID: f.WorkspaceID, FactoryID: f.ID, TaskSlug: req.TaskSlug,
		Title: req.Title, WorkItemID: req.WorkItemID, RunID: req.RunID,
		ScorerResultID: req.ScorerResultID, CommitSHA: req.CommitSHA,
		Trace: req.Trace, RepoRef: req.RepoRef, Repos: req.StartingRepoRefs,
	})
	if err != nil {
		return f18JSONErr(err)
	}
	if ledger != nil {
		_, _ = ledger.Append(c.Context(), audit.Event{
			OccurredAt: time.Now().UTC(), WorkspaceID: f.WorkspaceID,
			TaskID: "fac:" + f.ID, PrincipalID: p.ID,
			Action: "benchmark.task.promoted", Outcome: "ok",
		})
	}
	return c.Status(http.StatusCreated).JSON(fiber.Map{
		"task_slug": out.TaskSlug, "yaml": out.YAML,
		"starting_repo_refs":     out.StartingRepoRefs,
		"draft_success_criteria": out.DraftSuccessCriteria,
	})
}
