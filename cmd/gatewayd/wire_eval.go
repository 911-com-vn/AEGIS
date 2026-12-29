package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"time"

	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/budget"
	"github.com/aegis/aegis/internal/docpages"
	"github.com/aegis/aegis/internal/factory/definition"
	"github.com/aegis/aegis/internal/factory/eval"
	"github.com/aegis/aegis/internal/factory/worker"
	"github.com/aegis/aegis/internal/queue"
	"github.com/aegis/aegis/internal/router"
	"github.com/jackc/pgx/v5/pgxpool"
)

// wireEval builds F18 scorers and benchmarks.
func wireEval(pool *pgxpool.Pool, defStore *definition.PostgresStore, workerSvc *worker.Service,
	ledger audit.Ledger, taskBudget budget.TaskBudget, wiEnq queue.Enqueuer) *router.EvalDeps {
	// ---- F18: Scorers + Benchmarks ----
	evalStore := eval.NewPostgresStore(pool)
	runCtx := eval.NewPostgresRunContextResolver(pool)
	var trialPreparer eval.TrialPreparer
	if workerSvc != nil {
		trialPreparer = workerSvc
	}
	jobEnq := &f18JobEnqueuer{}
	evalSvc := eval.NewService(eval.Config{
		Store:              evalStore,
		Definitions:        defStore,
		Budget:             taskBudget,
		Ledger:             ledger,
		RunEnqueuer:        wiEnq,
		Enqueuer:           jobEnq,
		RunContextResolver: runCtx,
		Transcripts:        runCtx,
		TrialPreparer:      trialPreparer,
		PracticeClones:     newPracticeCloneManagerFromEnv(),
		PageEvidence:       docpagesEvidenceResolver{store: docpages.New(pool)},
		Env:                os.Environ(),
	})
	jobEnq.svc = evalSvc
	evalDeps := &router.EvalDeps{
		Store: evalStore, Service: evalSvc, Factory: defStore,
		RunContext: func(ctx context.Context, runID string) (eval.RunContext, error) {
			return runCtx.ResolveRun(ctx, runID)
		},
	}

	return evalDeps
}

// f18JobEnqueuer runs eval jobs inline asynchronously, preserving the same
// single dispatch path (queue.Enqueue) for benchmark trials.
type f18JobEnqueuer struct{ svc *eval.Service }

func (e *f18JobEnqueuer) EnqueueEval(ctx context.Context, job eval.EnqueueJob) error {
	if e == nil || e.svc == nil {
		return fmt.Errorf("eval service unavailable")
	}
	go func() {
		bg, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		defer cancel()
		var err error
		switch job.Type {
		case "scorer:judge":
			var payload struct {
				ID string `json:"scorer_result_id"`
			}
			if json.Unmarshal(job.Payload, &payload) == nil && payload.ID != "" {
				err = e.svc.RunJudge(bg, payload.ID)
			}
		case "eval:tick":
			err = e.svc.Tick(bg)
		default:
			// benchmark:launch is picked up by the benchmark sweep.
		}
		if err != nil {
			log.Printf("gatewayd: eval job %s: %v", job.Type, err)
		}
	}()
	return nil
}
