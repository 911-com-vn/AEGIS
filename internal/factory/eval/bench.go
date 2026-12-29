package eval

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/aegis/aegis/internal/factory/blueprint"
	"github.com/aegis/aegis/internal/factory/definition"
	"github.com/aegis/aegis/internal/factory/workitem"
	"github.com/aegis/aegis/internal/queue"
)

var (
	practiceTemplateIDRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_$]{0,62}$`)
	practiceCloneDBRe    = regexp.MustCompile(`^aegis_trial_[A-Za-z0-9_-]{1,51}$`)
)

// PracticeCloneManager creates and drops ephemeral trial databases (B8, default off).
type PracticeCloneManager interface {
	Create(ctx context.Context, trialID, templateDB string) (string, error)
	Drop(ctx context.Context, trialID string) error
}

// PracticeCloneReconciler optionally cleans up orphaned aegis_trial_* clones
// left behind by a gateway crash or timed-out trial (F18-F1).
type PracticeCloneReconciler interface {
	Reconcile(ctx context.Context, ttl time.Duration) (int, error)
}

// TrialPreparer applies F17 worker.Service.Prepare + applySecurityFloor before
// any benchmark trial is dispatched (F18-F2).
type TrialPreparer interface {
	Prepare(ctx context.Context, req workitem.StageRequest) (workitem.PreparedInvocation, error)
}

// IsPracticeCloneDBName reports whether name matches the isolated trial clone prefix.
func IsPracticeCloneDBName(name string) bool {
	return practiceCloneDBRe.MatchString(strings.TrimSpace(name))
}

// IsPracticeTemplateAllowed enforces the server-side AEGIS_PRACTICE_TEMPLATE_ALLOWLIST
// (empty default = disabled) and strict identifier validation (F18-F1).
func IsPracticeTemplateAllowed(templateDB string, env []string) bool {
	tpl := strings.TrimSpace(templateDB)
	if !practiceTemplateIDRe.MatchString(tpl) {
		return false
	}
	switch strings.ToLower(tpl) {
	case "postgres", "template0", "template1", "aegis", "aegis_test", "aegis_prod", "production":
		return false
	}
	allowRaw := strings.TrimSpace(envValue(env, "AEGIS_PRACTICE_TEMPLATE_ALLOWLIST"))
	if allowRaw == "" {
		return false
	}
	for _, item := range strings.Split(allowRaw, ",") {
		if strings.TrimSpace(item) == tpl {
			return true
		}
	}
	return false
}

// sanitizePracticeDBURL ensures a practice clone URL never reuses the gateway's
// primary database credentials or database name (F18-F1).
func sanitizePracticeDBURL(rawURL string, env []string) error {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return errors.New("empty practice DB URL")
	}
	u, err := url.Parse(rawURL)
	if err != nil || (u.Scheme != "postgres" && u.Scheme != "postgresql") {
		return errors.New("practice DB URL must use postgres/postgresql scheme")
	}
	dbName := strings.TrimPrefix(u.Path, "/")
	if dbName != "" && !strings.HasPrefix(dbName, "aegis_trial_") && dbName != "trial" {
		if !practiceCloneDBRe.MatchString(dbName) {
			switch strings.ToLower(dbName) {
			case "postgres", "template0", "template1", "aegis", "aegis_test", "aegis_prod", "production":
				return errors.New("practice DB URL targets primary or system database")
			}
		}
	}
	practiceUser := ""
	practicePass := ""
	if u.User != nil {
		practiceUser = u.User.Username()
		practicePass, _ = u.User.Password()
	}
	for _, key := range []string{"AEGIS_PG_DSN", "AEGIS_TEST_PG", "DATABASE_URL"} {
		gwRaw := strings.TrimSpace(envValue(env, key))
		if gwRaw == "" {
			continue
		}
		if rawURL == gwRaw {
			return errors.New("practice DB URL matches gateway DSN")
		}
		gu, gerr := url.Parse(gwRaw)
		if gerr != nil {
			continue
		}
		gwUser := ""
		gwPass := ""
		if gu.User != nil {
			gwUser = gu.User.Username()
			gwPass, _ = gu.User.Password()
		}
		if gu.Host != "" && strings.EqualFold(u.Host, gu.Host) {
			if gwUser != "" && practiceUser == gwUser && (gwPass == "" || practicePass == gwPass) {
				return errors.New("practice DB URL reuses gateway database credentials")
			}
			if u.Path != "" && u.Path == gu.Path {
				return errors.New("practice DB URL targets gateway database")
			}
		}
	}
	return nil
}

// ReconcilePracticeClones drops orphaned aegis_trial_* databases older than ttl (F18-F1).
func (s *Service) ReconcilePracticeClones(ctx context.Context, ttl time.Duration) (int, error) {
	if s.cfg.PracticeClones == nil {
		return 0, nil
	}
	rec, ok := s.cfg.PracticeClones.(PracticeCloneReconciler)
	if !ok {
		return 0, nil
	}
	if ttl <= 0 {
		ttl = time.Hour
	}
	dropped, err := rec.Reconcile(ctx, ttl)
	if err == nil && dropped > 0 {
		s.audit(ctx, "", "", "eval:practice_clone", "f18.practice_clone.reconciled", strconv.Itoa(dropped))
	}
	return dropped, err
}

// checkBranchOverrideConflict enforces E0531_BENCHMARK_BRANCH_OVERRIDES (F18-F2).
func checkBranchOverrideConflict(cfg BenchConfig) error {
	if strings.TrimSpace(cfg.Branch) != "" && len(cfg.Workers) > 0 {
		return fmt.Errorf("%w: %s", ErrInvalidRequest, definition.ErrBenchmarkBranchOverride)
	}
	return nil
}

// TraceSource supplies a failed run's transcript and pinned commit for B7 promotion.
type TraceSource interface {
	Trace(ctx context.Context, workItemID, runID string) (transcript, commitSHA string, err error)
}

// TrialDispatcher is the seam for dispatching one benchmark trial as a real F16 work item.
type TrialDispatcher interface {
	DispatchTrial(ctx context.Context, req TrialDispatchRequest) (TrialDispatchResult, error)
}

// TrialDispatchRequest carries the pinned configuration to the F16 dispatch path.
type TrialDispatchRequest struct {
	CreatedBy            string
	WorkspaceID          string
	FactoryID            string
	DefinitionSnapshotID string
	BenchmarkRunID       string
	TrialID              string
	Configuration        string
	Task                 CompiledTask
	Suite                CompiledSuite
	Config               BenchConfig
	BudgetTenths         int
	PracticeDBURL        string
	Context              map[string]any
}

// TrialDispatchResult reports the dispatched run/work item and its terminal outcome.
type TrialDispatchResult struct {
	TrialID           string
	RunID             string
	WorkItemID        string
	TaskBudgetTaskID  string
	TerminalState     string // completed|failed|blocked|cancelled
	CostTenths        int64
	JudgeCostTenths   int64
	DurationMs        int64
	CorrectnessClass  string
	CorrectnessPassed *bool
	CorrectnessScore  *float64
	ErrorCode         string
	OutputText        string // evidence for the judge
}

// LaunchInput is the body of POST /api/v1/factories/{id}/benchmarks/{suite}/runs (§6.4).
type LaunchInput struct {
	WorkspaceID                   string
	FactoryID                     string
	DefinitionSnapshotID          string
	SuiteSlug                     string
	Configurations                []string
	Scorers                       []string
	Repetitions                   int
	MaxParallel                   int
	BudgetUSD                     *float64
	JudgeBudgetUSD                *float64
	IdempotencyKey                string
	CreatedBy                     string
	CandidateDefinitionSnapshotID string
	ProposalID                    string
}

// LaunchRun validates and creates a benchmark_runs + all benchmark_trials in one
// transaction (§5.3.2). Idempotent replay returns (run, trials, true, nil).
func (s *Service) LaunchRun(ctx context.Context, in LaunchInput) (BenchmarkRun, []BenchmarkTrial, bool, error) {
	if s.cfg.Store == nil {
		return BenchmarkRun{}, nil, false, ErrEvalUnavailable
	}
	def, err := s.compileSnapshot(ctx, in.DefinitionSnapshotID)
	if err != nil {
		return BenchmarkRun{}, nil, false, err
	}
	suite, ok := def.Suites[in.SuiteSlug]
	if !ok {
		return BenchmarkRun{}, nil, false, ErrNotFound
	}
	configs := in.Configurations
	if len(configs) == 0 {
		for _, c := range suite.Configurations {
			configs = append(configs, c.Name)
		}
	}
	knownCfg := make(map[string]bool, len(suite.Configurations))
	for _, c := range suite.Configurations {
		knownCfg[c.Name] = true
	}
	for _, name := range configs {
		if !knownCfg[name] {
			return BenchmarkRun{}, nil, false, fmt.Errorf("%w: %s", ErrInvalidRequest, ErrCodeUnknownConfiguration+":"+name)
		}
	}
	for _, c := range suite.Configurations {
		if err := checkBranchOverrideConflict(c); err != nil {
			return BenchmarkRun{}, nil, false, err
		}
	}
	reps := in.Repetitions
	if reps == 0 {
		reps = 1
	}
	if reps < 1 || reps > 10 {
		return BenchmarkRun{}, nil, false, fmt.Errorf("%w: %s", ErrInvalidRequest, "invalid_repetitions")
	}
	maxParallel := in.MaxParallel
	if maxParallel == 0 {
		maxParallel = suite.MaxParallel
	}
	if maxParallel < 1 || maxParallel > 16 {
		return BenchmarkRun{}, nil, false, fmt.Errorf("%w: %s", ErrInvalidRequest, "invalid_max_parallel")
	}
	for _, sc := range in.Scorers {
		c, ok := def.Scorers[sc]
		if !ok || !scorerApplicableToSuite(c, suite) {
			return BenchmarkRun{}, nil, false, fmt.Errorf("%w: %s", ErrInvalidRequest, ErrCodeScorerInapplicable+":"+sc)
		}
	}
	for _, t := range suite.Tasks {
		if !ValidateRepoRefs(t.StartingRepoRefs) {
			return BenchmarkRun{}, nil, false, fmt.Errorf("%w: %s", ErrInvalidRequest, definitionErrRepoSHA)
		}
	}
	budgetUSD := suite.BenchmarkBudgetUSD
	if in.BudgetUSD != nil {
		budgetUSD = *in.BudgetUSD
	}
	if envB := envValue(s.cfg.Env, "AEGIS_EVAL_BENCHMARK_BUDGET_USD"); budgetUSD <= 0 && envB != "" {
		if f, err := strconv.ParseFloat(envB, 64); err == nil {
			budgetUSD = f
		}
	}
	if budgetUSD <= 0 {
		return BenchmarkRun{}, nil, false, fmt.Errorf("%w: %s", ErrInvalidRequest, ErrCodeBudgetRequired)
	}
	judgeBudgetUSD := DefaultScorerBudgetUSD
	if in.JudgeBudgetUSD != nil {
		judgeBudgetUSD = *in.JudgeBudgetUSD
	} else if raw := envValue(s.cfg.Env, "AEGIS_SCORER_BUDGET_USD"); raw != "" {
		if f, err := strconv.ParseFloat(raw, 64); err == nil {
			judgeBudgetUSD = f
		}
	}
	// Persist suite + tasks (immutable snapshot) before launching trials.
	suiteRec, taskRecs := suiteRecords(suite, in.WorkspaceID, in.FactoryID, def.SnapshotID)
	if err := s.cfg.Store.UpsertBenchmarkSuite(ctx, suiteRec, taskRecs); err != nil {
		return BenchmarkRun{}, nil, false, err
	}
	taskIDBySlug := make(map[string]string, len(taskRecs))
	for _, t := range taskRecs {
		taskIDBySlug[t.TaskSlug] = t.ID
	}
	runID, err := NewID("brun_")
	if err != nil {
		return BenchmarkRun{}, nil, false, err
	}
	now := s.cfg.Now().UTC()
	scorers := append([]string{CorrectnessScorer}, in.Scorers...)
	var faultProfile []string
	for _, t := range suite.Tasks {
		if t.Harness != nil {
			for _, f := range t.Harness.InjectFaults {
				faultProfile = append(faultProfile, t.Slug+":"+f.Kind+":"+f.Target)
			}
		}
	}
	envFingerprint := ComputeEnvFingerprint(EnvFingerprintInput{
		SuiteSHA256:          suite.SHA256,
		DefinitionSnapshotID: def.SnapshotID,
		FaultProfile:         faultProfile,
	})
	params := map[string]any{
		"configurations":                   configs,
		"scorers":                          scorers,
		"repetitions":                      reps,
		"max_parallel":                     maxParallel,
		"candidate_definition_snapshot_id": nullIfEmpty(in.CandidateDefinitionSnapshotID),
		"proposal_id":                      nullIfEmpty(in.ProposalID),
		"env_fingerprint":                  envFingerprint,
	}
	trials := make([]BenchmarkTrial, 0, len(configs)*len(taskRecs)*reps)
	for _, cfgName := range configs {
		for _, t := range taskRecs {
			for rep := 1; rep <= reps; rep++ {
				tid, err := NewID("trial_")
				if err != nil {
					return BenchmarkRun{}, nil, false, err
				}
				trials = append(trials, BenchmarkTrial{
					ID: tid, BenchmarkRunID: runID, SuiteID: suiteRec.ID,
					TaskID: t.ID, TaskSlug: t.TaskSlug,
					ConfigurationName: cfgName, Repetition: rep,
					Status: TrialQueued, CreatedAt: now,
				})
			}
		}
	}
	run := BenchmarkRun{
		ID: runID, WorkspaceID: in.WorkspaceID, FactoryID: in.FactoryID,
		DefinitionSnapshotID: in.DefinitionSnapshotID, SuiteID: suiteRec.ID,
		SuiteSlug: in.SuiteSlug, Status: RunQueued, Params: params,
		TrialsTotal: len(trials), BudgetUSD: budgetUSD, JudgeBudgetUSD: judgeBudgetUSD,
		IdempotencyKey: in.IdempotencyKey, CreatedBy: in.CreatedBy, CreatedAt: now,
	}
	created, createdTrials, replay, err := s.cfg.Store.CreateBenchmarkRun(ctx, run, trials)
	if err != nil || replay {
		return created, createdTrials, replay, err
	}
	_ = s.enqueue(ctx, EnqueueJob{
		Type: "benchmark:launch", Queue: "eval", TaskID: created.ID,
		Payload: judgeJobPayload(created.ID), MaxRetry: 3,
	})
	return created, createdTrials, false, nil
}

const definitionErrRepoSHA = "E0514_BENCHMARK_REPO_SHA"

func scorerApplicableToSuite(sc *CompiledScorer, suite *CompiledSuite) bool {
	if sc == nil {
		return false
	}
	switch targetKindFor(sc) {
	case TargetWorker:
		if suite.TargetKind != TargetWorker {
			return false
		}
		for _, w := range sc.Workers {
			if w == suite.TargetRef {
				return true
			}
		}
	case TargetStage:
		if suite.TargetKind != TargetStage {
			return false
		}
		for _, st := range sc.Stages {
			if st == suite.TargetRef {
				return true
			}
		}
	case TargetTask:
		return true
	}
	return false
}

func suiteRecords(suite *CompiledSuite, workspaceID, factoryID, snapshotID string) (BenchmarkSuiteRecord, []BenchmarkTaskRecord) {
	rec := BenchmarkSuiteRecord{
		ID: suite.ID, WorkspaceID: workspaceID, FactoryID: factoryID,
		DefinitionSnapshotID: snapshotID, SuiteSlug: suite.Slug,
		Name: suite.Name, Description: suite.Description,
		TargetKind: suite.TargetKind, TargetRef: suite.TargetRef,
		SuiteSHA256: suite.SHA256, Manifest: suite.Manifest,
		CreatedAt: time.Now().UTC(),
	}
	if rec.ID == "" {
		rec.ID, _ = NewID("bench_")
	}
	tasks := make([]BenchmarkTaskRecord, 0, len(suite.Tasks))
	for _, t := range suite.Tasks {
		id, _ := NewID("btask_")
		tasks = append(tasks, BenchmarkTaskRecord{
			ID: id, SuiteID: rec.ID, TaskSlug: t.Slug, Position: t.Position,
			Title: t.Title, Prompt: t.Prompt, SuccessCriteria: t.SuccessCriteria,
			Tags: t.Tags, StartingRepoRefs: t.StartingRepoRefs, TaskSHA256: t.SHA256,
			CreatedAt: rec.CreatedAt,
		})
	}
	return rec, tasks
}

// SyncBenchmarks compiles and upserts all suites/tasks of an immutable F15 snapshot.
func (s *Service) SyncBenchmarks(ctx context.Context, snapID string) error {
	if s.cfg.Store == nil {
		return nil
	}
	def, err := s.compileSnapshot(ctx, snapID)
	if err != nil {
		return err
	}
	for _, slug := range SortedSlugs(def.Suites) {
		rec, tasks := suiteRecords(def.Suites[slug], def.WorkspaceID, def.FactoryID, snapID)
		if err := s.cfg.Store.UpsertBenchmarkSuite(ctx, rec, tasks); err != nil {
			return err
		}
	}
	return nil
}

// DispatchTrials claims queued trials respecting max_parallel and dispatches them
// through TrialDispatcher or the single queue.Enqueuer path (F18 §5.3.3, R19).
func (s *Service) DispatchTrials(ctx context.Context, runID string, dispatcher TrialDispatcher) (int, error) {
	if s.cfg.Store == nil {
		return 0, ErrEvalUnavailable
	}
	run, err := s.cfg.Store.GetBenchmarkRun(ctx, runID)
	if err != nil {
		return 0, err
	}
	maxParallel := DefaultMaxParallel
	if v, ok := intVal(run.Params["max_parallel"]); ok && v > 0 {
		maxParallel = v
	}
	claimed, err := s.cfg.Store.ClaimTrials(ctx, runID, maxParallel, s.cfg.Now().UTC(), 0)
	if err != nil || len(claimed) == 0 {
		return len(claimed), err
	}
	_, tasks, err := s.cfg.Store.GetBenchmarkSuite(ctx, run.DefinitionSnapshotID, run.SuiteSlug)
	if err != nil {
		return 0, fmt.Errorf("get benchmark suite: %w", err)
	}
	def, err := s.compileSnapshot(ctx, run.DefinitionSnapshotID)
	if err != nil {
		return 0, fmt.Errorf("compile snapshot: %w", err)
	}
	compiledSuite := def.Suites[run.SuiteSlug]
	taskByID := make(map[string]BenchmarkTaskRecord, len(tasks))
	for _, t := range tasks {
		taskByID[t.ID] = t
	}
	cfgByName := make(map[string]BenchConfig, len(compiledSuite.Configurations))
	for _, c := range compiledSuite.Configurations {
		cfgByName[c.Name] = c
	}
	budgetPerTrial := run.BudgetUSD / float64(max(run.TrialsTotal, 1))
	// floor to tenths, minimum 1 tenth
	budgetTenths := int(budgetPerTrial * 1000)
	if budgetTenths < 1 {
		budgetTenths = 1
	}
	dispatched := 0
	for _, tr := range claimed {
		taskRec := taskByID[tr.TaskID]
		ct := compiledSuite.TaskBySlug[taskRec.TaskSlug]
		cfg := cfgByName[tr.ConfigurationName]
		practiceURL := ""
		if compiledSuite.PracticeClone.Enabled {
			if s.cfg.PracticeClones == nil || !IsPracticeTemplateAllowed(compiledSuite.PracticeClone.TemplateDB, s.cfg.Env) {
				tr.Status = TrialFailed
				tr.ErrorCode = "practice_clone_disallowed"
				_ = s.cfg.Store.SaveTrial(ctx, tr)
				continue
			}
			dbURL, cerr := s.cfg.PracticeClones.Create(ctx, tr.ID, compiledSuite.PracticeClone.TemplateDB)
			if cerr != nil {
				tr.Status = TrialFailed
				tr.ErrorCode = "practice_clone_failed"
				_ = s.cfg.Store.SaveTrial(ctx, tr)
				continue
			}
			if uerr := sanitizePracticeDBURL(dbURL, s.cfg.Env); uerr != nil {
				_ = s.dropPractice(ctx, tr.ID)
				tr.Status = TrialFailed
				tr.ErrorCode = "practice_clone_unsafe_url"
				_ = s.cfg.Store.SaveTrial(ctx, tr)
				continue
			}
			practiceURL = dbURL
		}
		if err := checkBranchOverrideConflict(cfg); err != nil {
			_ = s.dropPractice(ctx, tr.ID)
			tr.Status = TrialFailed
			tr.ErrorCode = definition.ErrBenchmarkBranchOverride
			_ = s.cfg.Store.SaveTrial(ctx, tr)
			continue
		}
		var preparedCtx map[string]any
		// A dispatcher goes through F16, which prepares the worker itself.
		if s.cfg.TrialPreparer != nil && dispatcher == nil {
			workerName := compiledSuite.TargetRef
			if compiledSuite.TargetKind != TargetWorker || workerName == "" {
				workerName = "foreman"
			}
			snap := definition.Snapshot{ID: run.DefinitionSnapshotID, FactoryID: run.FactoryID, WorkspaceID: run.WorkspaceID}
			if s.cfg.Definitions != nil {
				if loaded, lerr := s.cfg.Definitions.Snapshot(ctx, run.DefinitionSnapshotID); lerr == nil {
					snap = loaded
				}
			}
			inv, perr := s.cfg.TrialPreparer.Prepare(ctx, workitem.StageRequest{
				WorkItem: workitem.WorkItem{
					ID: "wi_" + tr.ID, WorkspaceID: run.WorkspaceID, FactoryID: run.FactoryID,
					DefinitionSnapshotID: run.DefinitionSnapshotID, CreatedBy: run.CreatedBy,
					BudgetTaskID: "tsk_" + tr.ID, BudgetLimitTenths: int64(budgetTenths),
				},
				Snapshot:  snap,
				StageName: "benchmark",
				StageSpec: blueprint.StageSpec{Name: "benchmark", Worker: workerName, Prompt: ct.Prompt},
				RunID:     "run_" + tr.ID,
				Attempt:   1,
				Context: map[string]any{
					"benchmark_run_id": runID, "trial_id": tr.ID,
					"configuration": tr.ConfigurationName, "task_slug": ct.Slug,
				},
			})
			if perr != nil {
				_ = s.dropPractice(ctx, tr.ID)
				tr.Status = TrialFailed
				tr.ErrorCode = "benchmark_security_floor_denied"
				_ = s.cfg.Store.SaveTrial(ctx, tr)
				continue
			}
			preparedCtx = map[string]any{
				"engine": inv.Engine, "model": inv.Model, "profile": inv.Profile,
				"isolation": inv.Isolation, "egress_broker": inv.EgressBroker,
				"runner_labels": inv.RunnerLabels, "worker_invocation_id": inv.WorkerInvocationID,
			}
		} else if dispatcher == nil && (len(cfg.Workers) > 0 || cfg.Runner != "" || cfg.Branch != "") {
			_ = s.dropPractice(ctx, tr.ID)
			tr.Status = TrialFailed
			tr.ErrorCode = "benchmark_override_requires_prepare"
			_ = s.cfg.Store.SaveTrial(ctx, tr)
			continue
		}
		var res TrialDispatchResult
		var derr error
		if dispatcher != nil {
			dctx := map[string]any{
				"benchmark_run_id": runID, "trial_id": tr.ID,
				"configuration": tr.ConfigurationName, "task_slug": ct.Slug,
				"starting_repo_refs": ct.StartingRepoRefs,
			}
			for k, v := range preparedCtx {
				dctx[k] = v
			}
			if practiceURL != "" {
				dctx["aegis_practice_db_url"] = practiceURL
				dctx["AEGIS_PRACTICE_DB_URL"] = practiceURL
			}
			snapID := run.DefinitionSnapshotID
			if cand, _ := run.Params["candidate_definition_snapshot_id"].(string); cand != "" && tr.ConfigurationName == "candidate" {
				snapID = cand
			}
			res, derr = dispatcher.DispatchTrial(ctx, TrialDispatchRequest{
				WorkspaceID: run.WorkspaceID, FactoryID: run.FactoryID,
				DefinitionSnapshotID: snapID, BenchmarkRunID: runID, CreatedBy: run.CreatedBy,
				TrialID: tr.ID, Configuration: tr.ConfigurationName,
				Task: ct, Suite: *compiledSuite, Config: cfg,
				BudgetTenths: budgetTenths, PracticeDBURL: practiceURL,
				Context: dctx,
			})
		} else if s.cfg.RunEnqueuer != nil {
			runIDNew := "run_" + tr.ID
			res.RunID = runIDNew
			res.WorkItemID = "wi_" + tr.ID
			res.TaskBudgetTaskID = "tsk_" + tr.ID
			ectx := map[string]any{
				"benchmark_run_id": runID, "trial_id": tr.ID,
				"source": "benchmark", "work_item_id": res.WorkItemID,
				"definition_snapshot_id": run.DefinitionSnapshotID,
				"configuration":          tr.ConfigurationName, "task_slug": ct.Slug,
				"starting_repo_refs": ct.StartingRepoRefs,
			}
			for k, v := range preparedCtx {
				ectx[k] = v
			}
			if practiceURL != "" {
				ectx["aegis_practice_db_url"] = practiceURL
				ectx["AEGIS_PRACTICE_DB_URL"] = practiceURL
			}
			_, derr = s.cfg.RunEnqueuer.Enqueue(ctx, queue.DispatchTask{
				WorkspaceID: run.WorkspaceID, PrincipalID: run.CreatedBy,
				TaskID: "tsk_" + tr.ID, RunID: runIDNew, Prompt: ct.Prompt,
				Context: ectx,
			})
		} else {
			derr = ErrEvalUnavailable
		}
		if derr != nil {
			tr.Status = TrialFailed
			tr.ErrorCode = res.ErrorCode
			if tr.ErrorCode == "" {
				tr.ErrorCode = "benchmark_dispatch_failed"
			}
			s.logf("trial %s dispatch: %v", tr.ID, derr)
			_ = s.dropPractice(ctx, tr.ID)
		} else {
			tr.Status = TrialRunning
			tr.RunID = res.RunID
			tr.WorkItemID = res.WorkItemID
			tr.TaskBudgetTaskID = res.TaskBudgetTaskID
			if res.TerminalState != "" {
				// Synchronous dispatcher (dev/test harness): finalize immediately.
				tr = applyTerminalResult(tr, res, s.cfg.Now().UTC())
				_ = s.dropPractice(ctx, tr.ID)
			}
		}
		if err := s.cfg.Store.SaveTrial(ctx, tr); err != nil {
			return dispatched, err
		}
		if res.TerminalState != "" && derr == nil {
			_ = s.recomputeRunCosts(ctx, runID)
			_ = s.ScoreTrial(ctx, runID, tr.ID)
			_ = s.finalizeRunIfDone(ctx, runID)
		}
		dispatched++
	}
	return dispatched, nil
}

func (s *Service) dropPractice(ctx context.Context, trialID string) error {
	if s.cfg.PracticeClones == nil {
		return nil
	}
	return s.cfg.PracticeClones.Drop(ctx, trialID)
}

func applyTerminalResult(tr BenchmarkTrial, res TrialDispatchResult, now time.Time) BenchmarkTrial {
	switch strings.ToLower(res.TerminalState) {
	case "completed", "finished", "done":
		tr.Status = TrialCompleted
	case "blocked":
		tr.Status = TrialBlocked
	case "cancelled":
		tr.Status = TrialCancelled
	default:
		tr.Status = TrialFailed
	}
	tr.CostTenths = res.CostTenths
	tr.JudgeCostTenths = res.JudgeCostTenths
	ms := res.DurationMs
	tr.DurationMs = &ms
	tr.CorrectnessClass = res.CorrectnessClass
	tr.CorrectnessPassed = res.CorrectnessPassed
	tr.CorrectnessScore = res.CorrectnessScore
	tr.ErrorCode = res.ErrorCode
	if tr.RunID == "" {
		tr.RunID = res.RunID
	}
	if tr.WorkItemID == "" {
		tr.WorkItemID = res.WorkItemID
	}
	if tr.TaskBudgetTaskID == "" {
		tr.TaskBudgetTaskID = res.TaskBudgetTaskID
	}
	tr.CompletedAt = &now
	return tr
}

// OnTrialTerminal is called from the F16 run-terminal hook for async trial runs.
// It resolves the owning benchmark run by run_id / work_item_id and finalizes it.
func (s *Service) OnTrialTerminal(ctx context.Context, res TrialDispatchResult) error {
	if s.cfg.Store == nil || (res.RunID == "" && res.WorkItemID == "" && res.TrialID == "") {
		return nil
	}
	runs, err := s.cfg.Store.ListBenchmarkRuns(ctx, "", 100)
	if err != nil {
		return err
	}
	for _, run := range runs {
		trials, _, err := s.cfg.Store.ListTrials(ctx, run.ID, "", 200)
		if err != nil {
			return err
		}
		for _, t := range trials {
			if (res.TrialID != "" && t.ID == res.TrialID) ||
				(res.RunID != "" && t.RunID == res.RunID) ||
				(res.WorkItemID != "" && t.WorkItemID == res.WorkItemID) {
				return s.FinalizeTrial(ctx, run.ID, t.ID, res)
			}
		}
	}
	return ErrNotFound
}

// FinalizeTrial records an async trial terminal result and updates run costs.
func (s *Service) FinalizeTrial(ctx context.Context, runID, trialID string, res TrialDispatchResult) error {
	if s.cfg.Store == nil {
		return ErrEvalUnavailable
	}
	trials, _, err := s.cfg.Store.ListTrials(ctx, runID, "", 200)
	if err != nil {
		return err
	}
	var tr *BenchmarkTrial
	for i := range trials {
		if trials[i].ID == trialID {
			tr = &trials[i]
			break
		}
	}
	if tr == nil {
		return ErrNotFound
	}
	*tr = applyTerminalResult(*tr, res, s.cfg.Now().UTC())
	if res.OutputText != "" {
		s.trialOutput.Store(trialID, res.OutputText)
	}
	_ = s.dropPractice(ctx, trialID)
	if err := s.cfg.Store.SaveTrial(ctx, *tr); err != nil {
		return err
	}
	if err := s.recomputeRunCosts(ctx, runID); err != nil {
		return err
	}
	// Score before closing the run, so a completed report has every grade. A
	// failed judge must not leave the run open.
	scoreErr := s.ScoreTrial(ctx, runID, trialID)
	if err := s.finalizeRunIfDone(ctx, runID); err != nil {
		return err
	}
	return scoreErr
}

func (s *Service) recomputeRunCosts(ctx context.Context, runID string) error {
	trials, _, err := s.cfg.Store.ListTrials(ctx, runID, "", 200)
	if err != nil {
		return err
	}
	var runCost, judgeCost int64
	for _, t := range trials {
		runCost += t.CostTenths
		judgeCost += t.JudgeCostTenths
	}
	return s.cfg.Store.UpdateRunCosts(ctx, runID, runCost, judgeCost)
}

func (s *Service) finalizeRunIfDone(ctx context.Context, runID string) error {
	run, err := s.cfg.Store.GetBenchmarkRun(ctx, runID)
	if err != nil || run.Status == RunCancelled || run.Status == RunCompleted {
		return err
	}
	trials, _, err := s.cfg.Store.ListTrials(ctx, runID, "", 200)
	if err != nil {
		return err
	}
	allTerminal := len(trials) == run.TrialsTotal
	for _, t := range trials {
		switch t.Status {
		case TrialQueued, TrialDispatching, TrialRunning:
			allTerminal = false
		}
	}
	now := s.cfg.Now().UTC()
	if !allTerminal {
		if run.Status == RunQueued {
			_ = s.cfg.Store.SetRunStatus(ctx, runID, RunRunning, false, now)
		}
		return nil
	}
	if err := s.cfg.Store.SetRunStatus(ctx, runID, RunCompleted, true, now); err != nil {
		return err
	}
	s.audit(ctx, run.WorkspaceID, run.FactoryID, "brun:"+run.ID, "benchmark.run.completed", "ok")
	return nil
}

// ScoreTrial inserts benchmark-triggered scorer_results (including __correctness__)
// for all terminal scorers of a trial and evaluates them.
func (s *Service) ScoreTrial(ctx context.Context, runID, trialID string) error {
	if s.cfg.Store == nil {
		return nil
	}
	run, err := s.cfg.Store.GetBenchmarkRun(ctx, runID)
	if err != nil {
		return err
	}
	trials, _, err := s.cfg.Store.ListTrials(ctx, runID, "", 200)
	if err != nil {
		return err
	}
	var tr *BenchmarkTrial
	for i := range trials {
		if trials[i].ID == trialID {
			tr = &trials[i]
			break
		}
	}
	if tr == nil {
		return ErrNotFound
	}
	suite, tasks, err := s.cfg.Store.GetBenchmarkSuite(ctx, run.DefinitionSnapshotID, run.SuiteSlug)
	if err != nil {
		return err
	}
	def, err := s.compileSnapshot(ctx, run.DefinitionSnapshotID)
	if err != nil {
		return err
	}
	scorers := []string{CorrectnessScorer}
	if arr, ok := run.Params["scorers"].([]any); ok {
		for _, v := range arr {
			if slug, ok := v.(string); ok && slug != CorrectnessScorer {
				scorers = append(scorers, slug)
			}
		}
	}
	_ = suite
	budgetID := BudgetTaskID("", "", runID)
	s.EnsureLimit(budgetID, usdToTenths(run.JudgeBudgetUSD))
	now := s.cfg.Now().UTC()
	var firstErr error
	for _, slug := range scorers {
		sha := sha256Hex("__correctness__|" + run.SuiteSlug)
		name := "Correctness"
		if slug != CorrectnessScorer {
			sc := def.Scorers[slug]
			if sc == nil || !sc.Enabled {
				continue
			}
			sha, name = sc.SHA256, sc.Name
		}
		id, err := NewID("scor_")
		if err != nil {
			return err
		}
		row := ScorerResult{
			ID: id, WorkspaceID: run.WorkspaceID, FactoryID: run.FactoryID,
			DefinitionSnapshotID: run.DefinitionSnapshotID, ScorerSlug: slug,
			ScorerName: name, ScorerSHA256: sha, TargetKind: TargetTask,
			WorkItemID: tr.WorkItemID, RunID: nullIfEmpty(tr.RunID), TrialID: tr.ID,
			SubjectKind: SubjectTrial, SubjectID: tr.ID, Status: ScorerQueued,
			BudgetTaskID: budgetID, Sampled: false, Trigger: TriggerBenchmark,
			IsCurrent: true, DedupeKey: "benchmark|" + runID + "|" + tr.ID + "|" + slug,
			CreatedAt: now,
		}
		created, inserted, err := s.cfg.Store.InsertScorerResult(ctx, row)
		if err != nil {
			firstErr = err
			continue
		}
		if inserted {
			if out, ok := s.trialOutput.Load(tr.ID); ok {
				s.storeTranscript(created.ID, out.(string), nil)
			}
			if slug == CorrectnessScorer && tr.CorrectnessPassed != nil {
				// Built-in correctness scorer maps trial terminal outcome directly.
				var taskInfo BenchmarkTaskRecord
				for _, t := range tasks {
					if t.ID == tr.TaskID {
						taskInfo = t
						break
					}
				}
				label := "fail"
				score := 0.0
				if *tr.CorrectnessPassed {
					label, score = "pass", 1.0
				}
				passed := *tr.CorrectnessPassed
				created.Status = ScorerSucceeded
				created.Classification = label
				created.Score = &score
				created.Passed = &passed
				created.Reasoning = "[correctness] " + taskInfo.SuccessCriteria
				created.JudgeProvider = "builtin"
				done := now
				created.CompletedAt = &done
				_ = s.cfg.Store.SaveScorerResult(ctx, created)
			} else if err := s.RunJudge(ctx, created.ID); err != nil {
				firstErr = err
			}
		}
	}
	return firstErr
}

// GetReport loads a run and aggregates its canonical §6.5 report (+ B8 delta).
func (s *Service) GetReport(ctx context.Context, runID string) (Report, error) {
	run, err := s.cfg.Store.GetBenchmarkRun(ctx, runID)
	if err != nil {
		return Report{}, err
	}
	suite, tasks, err := s.cfg.Store.GetBenchmarkSuite(ctx, run.DefinitionSnapshotID, run.SuiteSlug)
	if err != nil {
		return Report{}, err
	}
	trials, _, err := s.cfg.Store.ListTrials(ctx, runID, "", 200)
	if err != nil {
		return Report{}, err
	}
	results, err := s.cfg.Store.ListScorerResults(ctx, ScorerResultFilter{
		FactoryID: run.FactoryID, Limit: 200, Current: boolPtr(true),
	})
	if err != nil {
		return Report{}, err
	}
	byTrial := make(map[string]bool, len(trials))
	for _, t := range trials {
		byTrial[t.ID] = true
	}
	filtered := results[:0]
	for _, r := range results {
		if byTrial[r.TrialID] {
			filtered = append(filtered, r)
		}
	}
	return BuildReport(run, suite, tasks, trials, filtered), nil
}

// CancelRun marks the run cancelled and cancels queued trials (B4/§5.3.7).
// SetCancelHook sets how a running trial is stopped. Call it before serving.
func (s *Service) SetCancelHook(hook func(ctx context.Context, runOrWorkItemID string) error) {
	s.cfg.CancelHook = hook
}

func (s *Service) CancelRun(ctx context.Context, runID string) (BenchmarkRun, error) {
	ok, err := s.cfg.Store.CancelRun(ctx, runID, s.cfg.Now().UTC())
	if err != nil {
		return BenchmarkRun{}, err
	}
	if !ok {
		return BenchmarkRun{}, ErrBenchmarkNotCancellable
	}
	if s.cfg.CancelHook != nil {
		trials, _, _ := s.cfg.Store.ListTrials(ctx, runID, "", 200)
		for _, t := range trials {
			// A trial dispatched as a work item has no run ID until it ends.
			id := t.RunID
			if id == "" {
				id = t.WorkItemID
			}
			if t.Status == TrialRunning && id != "" {
				if err := s.cfg.CancelHook(ctx, id); err != nil {
					s.logf("cancel trial %s: %v", t.ID, err)
				}
			}
		}
	}
	return s.cfg.Store.GetBenchmarkRun(ctx, runID)
}

// PromoteInput is the body of POST .../benchmarks/{suite}/tasks/promote (B7).
type PromoteInput struct {
	WorkspaceID    string
	FactoryID      string
	TaskSlug       string
	Title          string
	WorkItemID     string
	RunID          string
	ScorerResultID string
	CommitSHA      string
	Trace          string
	RepoRef        any   // single startingRepoRefs entry (shorthand or object)
	Repos          []any // startingRepoRefs override (must pin 40-hex SHA)
}

// PromoteOutput is the redacted golden-dataset task draft (never mutates active snapshot).
type PromoteOutput struct {
	TaskSlug             string `json:"task_slug"`
	YAML                 string `json:"yaml"`
	StartingRepoRefs     []any  `json:"starting_repo_refs"`
	DraftSuccessCriteria string `json:"draft_success_criteria"`
	Redactions           int    `json:"redactions"`
}

// PromoteTask extracts a failed trace into a redacted golden-dataset task draft
// pinned to an exact 40-hex commit SHA (B7). It never edits the active snapshot.
func (s *Service) PromoteTask(ctx context.Context, in PromoteInput) (PromoteOutput, error) {
	if in.TaskSlug == "" || !isSafeSlug(in.TaskSlug) {
		return PromoteOutput{}, ErrInvalidRequest
	}
	trace := in.Trace
	sha := in.CommitSHA
	reasoning := ""
	if in.ScorerResultID != "" && s.cfg.Store != nil {
		if r, err := s.cfg.Store.GetScorerResult(ctx, in.ScorerResultID); err == nil {
			reasoning = r.Reasoning
			if trace == "" {
				trace = r.Reasoning
			}
		}
	}
	if (trace == "" || sha == "") && s.cfg.TraceSource != nil {
		t, c, err := s.cfg.TraceSource.Trace(ctx, in.WorkItemID, in.RunID)
		if err == nil {
			if trace == "" {
				trace = t
			}
			if sha == "" {
				sha = c
			}
		}
	}
	cleanTrace, n1 := ScrubTranscript(trace)
	cleanReason, n2 := ScrubTranscript(reasoning)
	draft := "Verify the original task requirements are met; resolve the failure captured in the redacted trace."
	if strings.TrimSpace(cleanReason) != "" {
		draft = "Resolve the issue described in the evaluation feedback: " + strings.TrimSpace(cleanReason)
	}
	refs := in.Repos
	if len(refs) == 0 && in.RepoRef != nil {
		refs = []any{in.RepoRef}
	}
	if len(refs) == 0 && strings.Contains(sha, "@") {
		refs = []any{sha}
	}
	if len(refs) == 0 || !ValidateRepoRefs(refs) {
		return PromoteOutput{}, fmt.Errorf("%w: %s", ErrInvalidRequest, definitionErrRepoSHA)
	}
	title := in.Title
	if title == "" {
		title = in.TaskSlug
	}
	yamlOut := fmt.Sprintf("title: %q\nprompt: %q\nsuccessCriteria: %q\ntags:\n  - promoted\nstartingRepoRefs:\n",
		title, cleanTrace, draft)
	for _, ref := range refs {
		yamlOut += fmt.Sprintf("  - %q\n", fmt.Sprint(ref))
	}
	return PromoteOutput{
		TaskSlug: in.TaskSlug, YAML: yamlOut, StartingRepoRefs: refs,
		DraftSuccessCriteria: draft, Redactions: n1 + n2,
	}, nil
}

func isSafeSlug(s string) bool {
	if s == "" || len(s) > 64 {
		return false
	}
	for _, r := range s {
		if !((r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_') {
			return false
		}
	}
	return true
}
