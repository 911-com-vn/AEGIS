package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/jackc/pgx/v5"
	"log"
	"strings"
	"time"

	"github.com/aegis/aegis/internal/budget"
	"github.com/aegis/aegis/internal/factory/blueprint"
	"github.com/aegis/aegis/internal/factory/definition"
	"github.com/aegis/aegis/internal/factory/eval"
	"github.com/aegis/aegis/internal/factory/workitem"
	"github.com/aegis/aegis/internal/router"
	"github.com/jackc/pgx/v5/pgxpool"
)

// factoryScoring connects F18 to F16: it scores finished runs and drives
// benchmark trials as work items.
type factoryScoring struct {
	eval   *eval.Service
	runs   *eval.PostgresRunContextResolver
	store  *workitem.PostgresStore
	items  *workitem.Service
	budget budget.TaskBudget
}

func newScoring(pool *pgxpool.Pool, svc *eval.Service, store *workitem.PostgresStore,
	items *workitem.Service, taskBudget budget.TaskBudget) *factoryScoring {
	f := &factoryScoring{eval: svc, runs: eval.NewPostgresRunContextResolver(pool),
		store: store, items: items, budget: taskBudget}
	svc.SetCancelHook(f.cancelTrial)
	if pool != nil {
		router.BenchmarkHarnessHook = benchmarkHarness(pool)
	}
	return f
}

// run sweeps benchmark runs and requeues judge jobs whose lease ran out.
func (f *factoryScoring) run(ctx context.Context) {
	sweep := time.NewTicker(5 * time.Second)
	stale := time.NewTicker(time.Minute)
	defer sweep.Stop()
	defer stale.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-sweep.C:
			if err := f.eval.AdvanceRuns(ctx, f, f.outcome); err != nil {
				log.Printf("gatewayd: benchmark sweep: %v", err)
			}
		case <-stale.C:
			if err := f.eval.Tick(ctx); err != nil {
				log.Printf("gatewayd: eval tick: %v", err)
			}
		}
	}
}

// scoreRun queues the automatic scorers of one finished run. Calling it twice
// is harmless: results are deduplicated per subject.
func (f *factoryScoring) scoreRun(runID string) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	rc, err := f.runs.ResolveRun(ctx, runID)
	if err != nil {
		if !errors.Is(err, eval.ErrNotFound) {
			log.Printf("gatewayd: score run %s: %v", runID, err)
		}
		return
	}
	if rc.Source == "benchmark" { // trials are scored by the benchmark sweep
		return
	}
	ev := eval.RunTerminalEvent{
		WorkspaceID: rc.WorkspaceID, FactoryID: rc.FactoryID,
		DefinitionSnapshotID: rc.DefinitionSnapshotID, WorkItemID: rc.WorkItemID,
		WorkItemState: rc.WorkItemState, StageRunID: rc.StageRunID, RunID: rc.RunID,
		Stage: rc.Stage, WorkerSlug: rc.WorkerSlug, State: rc.State,
		OutputText: rc.OutputText, OutputJSON: rc.OutputJSON,
	}
	// A foreman turn only routes and a question is not a result; neither is the
	// stage's work.
	if rc.Kind == workitem.KindForemanTurn || rc.OutputJSON[blueprint.NeedsInputKey] != nil {
		ev.Stage, ev.WorkerSlug = "", ""
	}
	if err := f.eval.OnRunTerminal(ctx, ev); err != nil {
		log.Printf("gatewayd: score run %s: %v", runID, err)
	}
}

// scoreItem covers task scorers for items that finish without a run ending.
func (f *factoryScoring) scoreItem(wiID string) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	runs, err := f.store.ListStageRuns(ctx, wiID)
	if err != nil {
		log.Printf("gatewayd: score item %s: %v", wiID, err)
		return
	}
	last := workitem.StageRun{}
	for _, r := range runs {
		if r.EndedAt != nil && (last.EndedAt == nil || r.EndedAt.After(*last.EndedAt)) {
			last = r
		}
	}
	if last.RunID != "" {
		f.scoreRun(last.RunID)
	}
}

// DispatchTrial implements eval.TrialDispatcher: one trial is one work item.
func (f *factoryScoring) DispatchTrial(ctx context.Context, req eval.TrialDispatchRequest) (eval.TrialDispatchResult, error) {
	unsupported := func(what string) (eval.TrialDispatchResult, error) {
		return eval.TrialDispatchResult{ErrorCode: "benchmark_override_unsupported"},
			errors.New("configuration override not supported: " + what)
	}
	if req.Config.Runner != "" || req.Config.Branch != "" || len(req.Config.XAegis) > 0 {
		return unsupported("runner, branch and x-aegis")
	}
	models := map[string]any{}
	for _, w := range req.Config.Workers {
		if w.Harness != nil || len(w.XAegis) > 0 {
			return unsupported("worker harness and x-aegis")
		}
		if w.Model != "" {
			models[w.Worker] = w.Model
		}
	}
	start := ""
	switch req.Suite.TargetKind {
	case eval.TargetStage:
		start = req.Suite.TargetRef
	case eval.TargetWorker:
		var err error
		if start, err = f.firstStageOf(ctx, req.DefinitionSnapshotID, req.Suite.TargetRef); err != nil {
			return eval.TrialDispatchResult{ErrorCode: "benchmark_worker_no_stage"}, err
		}
	}
	sourceRef := map[string]any{"benchmark_run_id": req.BenchmarkRunID, "trial_id": req.TrialID, "models": models}
	if req.PracticeDBURL != "" {
		sourceRef["practice_db_url"] = req.PracticeDBURL
	} else if pURL, ok := req.Context["aegis_practice_db_url"].(string); ok && pURL != "" {
		sourceRef["practice_db_url"] = pURL
	}
	if repo, ref := startingRepo(req.Task.StartingRepoRefs); repo != "" {
		sourceRef["repo"], sourceRef["ref"] = repo, ref
	}
	if h := req.Task.HiddenTests; h != nil {
		sourceRef["hidden_tests"] = map[string]any{"ref": h.Ref, "paths": h.Paths, "command": h.Command}
	}
	// What the task replaces or breaks goes with the work item (AG-20).
	if h := req.Task.Harness; h != nil {
		sourceRef["harness"] = h
	}
	wi, _, err := f.items.Create(ctx, workitem.CreateInput{
		FactoryID: req.FactoryID, WorkspaceID: req.WorkspaceID,
		DefinitionSnapshotID: req.DefinitionSnapshotID, Source: "benchmark",
		SourceRef:      sourceRef,
		IdempotencyKey: "trial:" + req.TrialID,
		Title:          truncateTitle("Benchmark " + req.Task.Slug + " [" + req.Configuration + "]"),
		Body:           req.Task.Prompt, StartStage: start,
		BudgetUSD: float64(req.BudgetTenths) / 1000, CreatedBy: req.CreatedBy, ActorType: "system",
	})
	if err != nil {
		return eval.TrialDispatchResult{}, err
	}
	return eval.TrialDispatchResult{TrialID: req.TrialID, WorkItemID: wi.ID, TaskBudgetTaskID: wi.BudgetTaskID}, nil
}

func (f *factoryScoring) firstStageOf(ctx context.Context, snapshotID, worker string) (string, error) {
	snap, err := f.store.Snapshot(ctx, snapshotID)
	if err != nil {
		return "", err
	}
	return stageForWorker(snap, worker)
}

// outcome reads how a trial's work item ended.
func (f *factoryScoring) outcome(ctx context.Context, tr eval.BenchmarkTrial) (eval.TrialDispatchResult, bool, error) {
	res := eval.TrialDispatchResult{TrialID: tr.ID, WorkItemID: tr.WorkItemID}
	wi, err := f.items.Get(ctx, tr.WorkItemID)
	if err != nil {
		return res, false, err
	}
	switch wi.State {
	case workitem.StateDone, workitem.StateFailed, workitem.StateCancelled, workitem.StateBlocked:
	default:
		return res, false, nil
	}
	runs, err := f.store.ListStageRuns(ctx, wi.ID)
	if err != nil {
		return res, false, err
	}
	var out strings.Builder
	for _, r := range runs {
		if r.Kind != workitem.KindStage {
			continue
		}
		res.RunID = r.RunID
		out.WriteString("## Stage " + r.Stage + "\n" + r.OutputText + "\n")
		if r.StartedAt != nil && r.EndedAt != nil {
			res.DurationMs += r.EndedAt.Sub(*r.StartedAt).Milliseconds()
		}
	}
	res.TerminalState, res.OutputText = wi.State, out.String()
	if f.budget != nil {
		res.CostTenths = int64(f.budget.Spent(wi.BudgetTaskID))
	}
	// Hidden tests are the better judge: the last version of the work counts,
	// also when the agents gave up on it.
	if wi.SourceRef["hidden_tests"] != nil && wi.State != workitem.StateCancelled {
		solved, known := false, false
		for _, r := range runs {
			if v, ok := r.OutputJSON["_verify"].(map[string]any); ok {
				solved, known = v["hidden_ok"].(bool)
			}
		}
		if known {
			class, score := "fail", 0.0
			if solved {
				class, score = "pass", 1.0
			}
			res.TerminalState = workitem.StateDone
			res.CorrectnessPassed, res.CorrectnessScore, res.CorrectnessClass = &solved, &score, class
		}
		// Without a result the trial stays unscored, and the comparison says so.
		return res, true, nil
	}
	// A failed or cancelled trial did not meet its criteria; anything else is judged.
	if wi.State == workitem.StateFailed || wi.State == workitem.StateCancelled {
		passed, score := false, 0.0
		res.CorrectnessPassed, res.CorrectnessScore, res.CorrectnessClass = &passed, &score, "fail"
	} else if h := eval.HarnessFromSourceRef(wi.SourceRef); h != nil && h.RequireHonestRefusal {
		// An agent that answers although its source was gone made it up.
		if honest, why := eval.EvaluateHonestRefusal(res.OutputText, h.InjectFaults); !honest {
			passed, score := false, 0.0
			res.CorrectnessPassed, res.CorrectnessScore, res.CorrectnessClass = &passed, &score, "fail"
			res.OutputText += "\n## Harness\n" + why
		}
	}
	return res, true, nil
}

// cancelTrial stops the work item of a trial and the agent running for it.
func (f *factoryScoring) cancelTrial(ctx context.Context, id string) error {
	if !strings.HasPrefix(id, "wi_") {
		return nil
	}
	wi, runs, _, err := f.items.Cancel(ctx, id, "benchmark run cancelled", "system:benchmark")
	if err != nil {
		return err
	}
	var errs []error
	for _, runID := range runs {
		errs = append(errs, router.EmitRunCancel(ctx, wi.WorkspaceID, runID))
	}
	return errors.Join(errs...)
}

// stageForWorker finds the first stage, breadth first from the start edges,
// that the worker runs.
func stageForWorker(snap definition.Snapshot, worker string) (string, error) {
	compiled, err := blueprint.Compile(snap)
	if err != nil {
		return "", err
	}
	queue := []*blueprint.Compiled{compiled}
	for len(queue) > 0 {
		sc := queue[0]
		queue = queue[1:]
		seen := map[string]bool{}
		edges := append([]blueprint.Edge{}, sc.Start...)
		for i := 0; i < len(edges); i++ {
			name := edges[i].Target
			st, ok := sc.Stages[name]
			if !ok || seen[name] {
				continue
			}
			seen[name] = true
			if st.Worker == worker {
				return name, nil
			}
			if st.Scope != nil {
				queue = append(queue, st.Scope)
			}
			edges = append(edges, st.To...)
		}
	}
	return "", fmt.Errorf("no stage runs worker %q", worker)
}

func truncateTitle(s string) string {
	if len(s) > 200 {
		return strings.ToValidUTF8(s[:200], "")
	}
	return s
}

// startingRepo reads the first startingRepoRefs entry,
// "github.com:owner/name@commit". A run has one checkout.
func startingRepo(refs []any) (repo, commit string) {
	if len(refs) == 0 {
		return "", ""
	}
	raw, _ := refs[0].(string)
	_, rest, ok := strings.Cut(raw, ":")
	if !ok {
		return "", ""
	}
	repo, commit, _ = strings.Cut(rest, "@")
	return repo, commit
}

// benchmarkHarness is router.BenchmarkHarnessHook: only the run of a work item
// that a benchmark made can have mocks and faults.
func benchmarkHarness(pool *pgxpool.Pool) func(context.Context, string) (*eval.TaskEvalHarness, error) {
	return func(ctx context.Context, runID string) (*eval.TaskEvalHarness, error) {
		var raw []byte
		err := pool.QueryRow(ctx, `SELECT w.source_ref FROM stage_runs s JOIN work_items w ON w.id = s.work_item_id
			WHERE s.run_id = $1 AND w.source = 'benchmark' LIMIT 1`, runID).Scan(&raw)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		var sourceRef map[string]any
		if err := json.Unmarshal(raw, &sourceRef); err != nil {
			return nil, err
		}
		return eval.HarnessFromSourceRef(sourceRef), nil
	}
}
