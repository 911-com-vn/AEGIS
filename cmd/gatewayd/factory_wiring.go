package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"time"

	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/automation"
	"github.com/aegis/aegis/internal/budget"
	"github.com/aegis/aegis/internal/factory/artifact"
	"github.com/aegis/aegis/internal/factory/definition"
	"github.com/aegis/aegis/internal/factory/eval"
	"github.com/aegis/aegis/internal/factory/integration"
	"github.com/aegis/aegis/internal/factory/integration/pgsource"
	"github.com/aegis/aegis/internal/factory/metrics"
	"github.com/aegis/aegis/internal/factory/selfimprove"
	"github.com/aegis/aegis/internal/factory/worker"
	"github.com/aegis/aegis/internal/factory/workitem"
	"github.com/aegis/aegis/internal/queue"
	"github.com/aegis/aegis/internal/router"
	"github.com/aegis/aegis/internal/workspace/routeadapter"
	"github.com/aegis/aegis/internal/workspace/security"
	"github.com/jackc/pgx/v5/pgxpool"
)

// wireFactoryPhases builds the F18/F19/F20 production dependencies from the
// shared Postgres pool. When AEGIS_PG_DSN is unset this is never called, so
// dev gateways mount none of these surfaces (same contract as F15–F17).
func wireFactoryPhases(
	pool *pgxpool.Pool,
	defStore *definition.PostgresStore,
	wiStore *workitem.PostgresStore,
	workItemSvc *workitem.Service,
	workerSvc *worker.Service,
	ledger audit.Ledger,
	taskBudget budget.TaskBudget,
	wiEnq queue.Enqueuer,
) (*router.EvalDeps, *router.WebhookDeps, *router.FactoryIntegrationDeps, *router.F20Deps, *router.F21Deps, automation.CronStore) {
	if pool == nil || defStore == nil {
		return nil, nil, nil, nil, nil, nil
	}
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
		TrialPreparer:      trialPreparer,
		Env:                os.Environ(),
	})
	jobEnq.svc = evalSvc
	evalDeps := &router.EvalDeps{
		Store: evalStore, Service: evalSvc, Factory: defStore,
		RunContext: func(ctx context.Context, runID string) (eval.RunContext, error) {
			return runCtx.ResolveRun(ctx, runID)
		},
	}

	// ---- F19: Webhook ingress + automations + reply/merge ----
	autoSource := pgsource.NewPostgresAutomationSource(pool)
	deliveryStore := integration.NewPostgresDeliveryStore(pool)
	secrets := integration.NewSecretResolver(os.Getenv("AEGIS_INTEGRATION_SECRETS_FILE"), "")
	admission := integration.NewAdmissionFromEnv()
	registry := integration.NewRegistry(&integration.OutboundHTTP{Timeout: 10 * time.Second}, nil)
	processor := &integration.Processor{
		Store:       deliveryStore,
		Registry:    registry,
		Automations: autoSource,
		Creator:     workItemSvc,
		Merge:       &integration.MergeHandler{Notifier: workItemSvc},
		Admission:   admission,
	}
	webhookDeps := &router.WebhookDeps{
		Store: deliveryStore, Registry: registry, Secrets: secrets,
		Bindings:  integration.NewPostgresWebhookBindingStore(pool),
		Enqueuer:  &f19DeliveryEnqueuer{processor: processor},
		Admission: admission, Ledger: ledger,
	}
	integrationDeps := &router.FactoryIntegrationDeps{
		FactoryStore: defStore, Automations: autoSource, Deliveries: deliveryStore,
		Registry: registry, Secrets: secrets, Creator: workItemSvc,
		Admission: admission, Ledger: ledger,
		PublicBaseURL: os.Getenv("AEGIS_PUBLIC_BASE_URL"),
	}

	// ---- F20: Self-improvement + Metrics + Artifacts ----
	siStore := selfimprove.NewPostgresStore(pool)
	siEngine := &selfimprove.Engine{
		Store:    siStore,
		Resolve:  f20ConfigResolver(defStore),
		Enqueuer: wiEnq,
		Budget:   taskBudget,
		Ledger:   ledger,
		Prepare:  workerSvc,
	}
	metricsSvc := metrics.NewService(metrics.NewPostgresSource(pool), metrics.NewPostgresSnapshotStore(pool))
	artifactDir := os.Getenv("AEGIS_ARTIFACT_DIR")
	if artifactDir == "" {
		artifactDir = "./data/artifacts"
	}
	artifactSvc := &artifact.Service{
		Store:  artifact.NewPostgresArtifactStore(pool),
		Blobs:  artifact.NewLocalBlobStore(artifactDir),
		Ledger: ledger,
	}
	f20Deps := &router.F20Deps{
		Factories: defStore, WorkItems: wiStore,
		Metrics: metricsSvc, SelfImprove: siEngine, SelfImproveStore: siStore,
		Artifacts: artifactSvc,
	}
	// ---- F21: Workspace Business Systems ----
	var f21Deps *router.F21Deps
	if backend := routeadapter.New(pool); backend != nil {
		if workItemSvc != nil {
			backend.AttachSecurity(security.Config{
				Store: backend.SecurityStore, Enqueuer: wiEnq,
				WorkItems: workItemSvc, Ledger: ledger,
			})
		}
		deps := router.F21DepsFromBackend(backend)
		deps.Ledger = ledger
		f21Deps = &deps
	}
	return evalDeps, webhookDeps, integrationDeps, f20Deps, f21Deps, autoSource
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
				ID string `json:"id"`
			}
			if json.Unmarshal(job.Payload, &payload) == nil && payload.ID != "" {
				_, err = e.svc.ClaimAndEvaluate(bg, payload.ID)
			}
		case "eval:tick":
			err = e.svc.Tick(bg)
		default:
			log.Printf("gatewayd: eval job %s deferred to benchmark launcher", job.Type)
		}
		if err != nil {
			log.Printf("gatewayd: eval job %s: %v", job.Type, err)
		}
	}()
	return nil
}

// f19DeliveryEnqueuer processes accepted webhook deliveries asynchronously
// after the 202 ACK, with delivery idempotency enforced by the store.
type f19DeliveryEnqueuer struct{ processor *integration.Processor }

func (e *f19DeliveryEnqueuer) EnqueueIntegration(ctx context.Context, deliveryRowID, source string) error {
	if e == nil || e.processor == nil {
		return fmt.Errorf("integration processor unavailable")
	}
	go func() {
		bg, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		if _, err := e.processor.Process(bg, deliveryRowID); err != nil {
			log.Printf("gatewayd: F19 delivery %s (%s): %v", deliveryRowID, source, err)
		}
	}()
	return nil
}

// f20ConfigResolver reads x-aegis.selfImprovement + opt-in scorer slugs from
// the factory's active definition snapshot (F20 §2.1/D1/D2).
func f20ConfigResolver(defs *definition.PostgresStore) selfimprove.ConfigResolver {
	return func(ctx context.Context, factoryID string) (selfimprove.Config, []string, selfimprove.AgentGuidance, error) {
		var cfg selfimprove.Config
		fac, err := defs.GetFactory(ctx, factoryID)
		if err != nil {
			return cfg, nil, selfimprove.AgentGuidance{}, err
		}
		snap, err := defs.Snapshot(ctx, fac.DefinitionID)
		if err != nil {
			return cfg, nil, selfimprove.AgentGuidance{}, err
		}
		tree, _ := definition.Parse(snap.Files)
		if tree == nil {
			return cfg, nil, selfimprove.AgentGuidance{}, fmt.Errorf("active definition snapshot unparseable")
		}
		if si, ok := tree.Factory.XAegis["selfImprovement"].(map[string]any); ok {
			b, _ := json.Marshal(si)
			_ = json.Unmarshal(b, &cfg)
		}
		var optIn []string
		for name, sc := range tree.Scorers {
			if xa, ok := sc.XAegis["selfImprovement"].(bool); ok && xa {
				optIn = append(optIn, name)
			}
		}
		// F20-F1: carry the full definition snapshot + parsed agent.md
		// frontmatter so worker.Service.PrepareImprovement can resolve the
		// F17 security floor from the same source as normal worker runs.
		g := selfimprove.ParseAgentGuidance(snap.Files)
		g.Snapshot = snap
		return cfg, optIn, g, nil
	}
}

// f20CronCreate materializes a cron occurrence into one F16 work item
// (source=cron) through the single queue.Enqueue dispatch path.
func f20CronCreate(svc *workitem.Service) automation.CronCreateFunc {
	return func(ctx context.Context, a automation.FactoryAutomation, occurrence string, scheduledAt time.Time) error {
		title := a.DisplayName
		if title == "" {
			title = a.Name
		}
		if title == "" {
			title = "Scheduled automation " + a.ID
		}
		_, _, err := svc.Create(ctx, workitem.CreateInput{
			FactoryID:            a.FactoryID,
			WorkspaceID:          a.WorkspaceID,
			DefinitionSnapshotID: a.DefinitionSnapshotID,
			Source:               "cron",
			SourceRef:            map[string]any{"provider": "cron", "automation_id": a.ID, "occurrence": occurrence},
			IdempotencyKey:       "cron:" + occurrence,
			Title:                title,
			Body:                 a.Prompt,
			CreatedBy:            "usr_automation",
			ActorType:            "system",
		})
		return err
	}
}
