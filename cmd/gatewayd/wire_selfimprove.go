package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"

	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/budget"
	"github.com/aegis/aegis/internal/factory/artifact"
	"github.com/aegis/aegis/internal/factory/definition"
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
	workerSvc *worker.Service, ledger audit.Ledger, taskBudget budget.TaskBudget, wiEnq queue.Enqueuer) *router.F20Deps {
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
	return f20Deps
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
