package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"strings"
	"time"

	gateway "github.com/aegis/aegis/cmd/gateway"
	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/budget"
	"github.com/aegis/aegis/internal/factory/artifact"
	"github.com/aegis/aegis/internal/factory/definition"
	"github.com/aegis/aegis/internal/factory/eval"
	"github.com/aegis/aegis/internal/factory/metrics"
	"github.com/aegis/aegis/internal/factory/selfimprove"
	"github.com/aegis/aegis/internal/factory/worker"
	"github.com/aegis/aegis/internal/factory/workitem"
	"github.com/aegis/aegis/internal/queue"
	"github.com/aegis/aegis/internal/router"
	"github.com/jackc/pgx/v5/pgxpool"
)

// wireSelfImprove builds F20 self-improvement, metrics and artifacts.
func wireSelfImprove(pool *pgxpool.Pool, defStore *definition.PostgresStore, wiStore *workitem.PostgresStore,
	workerSvc *worker.Service, evalSvc *eval.Service, ledger audit.Ledger, taskBudget budget.TaskBudget, wiEnq queue.Enqueuer) *router.F20Deps {
	// ---- F20: Self-improvement + Metrics + Artifacts ----
	siStore := selfimprove.NewPostgresStore(pool)
	members := &f20MemberProvider{pool: pool}
	var benchRunner selfimprove.BenchmarkRunner
	if evalSvc != nil {
		benchRunner = &f20EvalBenchmarkAdapter{evalSvc: evalSvc, defs: defStore}
	}
	siEngine := &selfimprove.Engine{
		Store:     siStore,
		Resolve:   f20ConfigResolver(defStore),
		Enqueuer:  wiEnq,
		Budget:    taskBudget,
		Ledger:    ledger,
		Prepare:   workerSvc,
		Members:   members,
		Benchmark: benchRunner,
		PRAdapter: newF20GitPRAdapterFromEnv(),
	}
	metricsSvc := metrics.NewService(metrics.NewPostgresSource(pool), metrics.NewPostgresSnapshotStore(pool))
	// AEGIS_ARTIFACT_DIR or ./data/artifacts.
	local := artifact.NewLocalBlobStore("")
	var blobs artifact.BlobStore = local
	if s3Store, s3err := artifact.NewS3BlobStoreFromEnv(); s3err != nil {
		log.Fatalf("gatewayd: AEGIS_ARTIFACT_S3_BUCKET configured but invalid: %v", s3err)
	} else if s3Store != nil {
		// Artifacts stored before the switch to S3 are still on this disk.
		blobs = artifact.FallbackBlobStore{BlobStore: s3Store, Old: local}
		log.Printf("gatewayd: F20 artifact blobs -> S3 (%s)", os.Getenv("AEGIS_ARTIFACT_S3_BUCKET"))
	}
	artifactSvc := &artifact.Service{
		Store:           artifact.NewPostgresArtifactStore(pool),
		Blobs:           blobs,
		Ledger:          ledger,
		PRs:             &pgPRUpserter{pool: pool},
		PRRepoAllowlist: f20PRRepoAllowlistFromEnv(),
	}
	f20Deps := &router.F20Deps{
		Factories: defStore, WorkItems: wiStore,
		Metrics: metricsSvc, SelfImprove: siEngine, SelfImproveStore: siStore,
		Reviewers:          members,
		Artifacts:          artifactSvc,
		CapabilityVerifier: newF20CapabilityVerifier(),
	}
	return f20Deps
}

// f20ConfigResolver reads x-aegis.selfImprovement + opt-in scorer slugs from
// the factory's active definition snapshot (F20 §2.1/D1/D2).
func f20ConfigResolver(defs *definition.PostgresStore) selfimprove.ConfigResolver {
	return func(ctx context.Context, factoryID string) (selfimprove.Config, []string, selfimprove.AgentGuidance, error) {
		fac, err := defs.GetFactory(ctx, factoryID)
		if err != nil {
			return selfimprove.Config{}, nil, selfimprove.AgentGuidance{}, err
		}
		snap, err := defs.Snapshot(ctx, fac.DefinitionID)
		if err != nil {
			return selfimprove.Config{}, nil, selfimprove.AgentGuidance{}, err
		}
		tree, _ := definition.Parse(snap.Files)
		if tree == nil {
			return selfimprove.Config{}, nil, selfimprove.AgentGuidance{}, fmt.Errorf("active definition snapshot unparseable")
		}
		cfg, errs := selfimprove.ParseConfig(snap.Files)
		if len(errs) > 0 {
			return selfimprove.Config{}, nil, selfimprove.AgentGuidance{}, fmt.Errorf("invalid selfImprovement config: %s", strings.Join(errs, ", "))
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

// improvementResultHook hands the end of an "imp:<proposal>" run to F20.
func improvementResultHook(engine *selfimprove.Engine) func(gateway.RunEvent) {
	return func(ev gateway.RunEvent) {
		proposalID, ok := strings.CutPrefix(ev.TaskID, "imp:")
		if !ok || !ev.Terminal {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if _, err := engine.HandleRunTerminal(ctx, proposalID, ev.RunID, ev.State, ev.OutputText, ev.ErrCode); err != nil {
			log.Printf("gatewayd: F20 improvement result %s (%s): %v", proposalID, ev.RunID, err)
		}
	}
}

// sweepImprovements fails improvement runs that never reported back.
func sweepImprovements(engine *selfimprove.Engine, maxAge time.Duration) {
	if maxAge <= 0 {
		maxAge = 2 * time.Hour
	}
	go func() {
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		for range ticker.C {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			if _, err := engine.FailStale(ctx, maxAge, router.EmitRunCancel); err != nil {
				log.Printf("gatewayd: F20 stale improvement runs: %v", err)
			}
			cancel()
		}
	}()
}
