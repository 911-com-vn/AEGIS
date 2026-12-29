package main

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/aegis/aegis/internal/cluster"
	"github.com/aegis/aegis/internal/factory/definition"
	"github.com/aegis/aegis/internal/factory/worker"
	"github.com/aegis/aegis/internal/factory/workitem"
	"github.com/aegis/aegis/internal/pages"
	"github.com/aegis/aegis/internal/playbook"
)

// Over a real database, with the real driver and the real worker resolver: a
// stage gets the approved pages and never a proposal, a benchmark gets neither.
func TestPlaybooksReachTheStagePrompt(t *testing.T) {
	dsn := os.Getenv("AEGIS_TEST_PG")
	if dsn == "" {
		t.Skip("set AEGIS_TEST_PG to run")
	}
	ctx := t.Context()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	ws := "ws_pbw_" + time.Now().Format("150405.000000")
	store := oneFactory{workitem.NewPostgresStore(pool), definition.Snapshot{ID: "fdef_pb", FactoryID: "fac_pb", WorkspaceID: ws, Files: []definition.File{
		{Path: "factory.yaml", Content: `schemaVersion: "0.2.0"
name: pb
repositories:
  - owner: acme
    name: app
workerDefaults:
  model: demo-model
blueprint:
  worker: foreman
  start:
    to: spec
  stages:
    spec:
      worker: impl
      prompt: THE-STAGE
      to: end
`},
		{Path: "workers/foreman/worker.md", Content: "---\nworkerRole: foreman\n---\n\nForeman.\n"},
		{Path: "workers/impl/worker.md", Content: "---\nworkerRole: custom\n---\n\nImplementer.\n"},
	}}}
	pb, sp := playbook.New(pool), playbook.Space(ws, "fac_pb")
	if _, err := pb.Write(ctx, sp, pages.Change{Path: "always/style.md", Content: "APPROVED-TEXT", Author: "usr_a"}); err != nil {
		t.Fatal(err)
	}
	if _, err := pb.Propose(ctx, sp, playbook.Proposal{Path: "always/style.md", Base: 1, Content: "PROPOSED-TEXT", Why: "x", ProposedBy: "agt"}); err != nil {
		t.Fatal(err)
	}
	for name, resolver := range map[string]workitem.WorkerResolver{"resolver": &worker.Service{Definitions: store}, "fallback": nil} {
		for source, want := range map[string]bool{"api": true, "benchmark": false} {
			task := &sentTask{}
			svc := workitem.NewService(workitem.Config{Store: store, Factory: store, Enqueuer: task, Playbooks: playbooksFor(pool)})
			if resolver != nil {
				svc.SetResolver(resolver)
			}
			wi, _, err := svc.Create(ctx, workitem.CreateInput{FactoryID: "fac_pb", Title: "Fix it", Body: "x", BudgetUSD: 1, CreatedBy: "usr_a", Source: source})
			if err != nil {
				t.Fatal(name, source, err)
			}
			if err := svc.Advance(ctx, wi.ID); err != nil {
				t.Fatal(name, source, err)
			}
			at := strings.Index(task.Prompt, "APPROVED-TEXT")
			if (at >= 0) != want || strings.Contains(task.Prompt, "PROPOSED-TEXT") || !strings.Contains(task.Prompt, "THE-STAGE") {
				t.Errorf("%s, %s prompt:\n%s", name, source, task.Prompt)
			}
			if want && strings.LastIndex(task.Prompt, "`ignored_instructions`") < at {
				t.Errorf("%s: the rules do not come after the playbooks", name)
			}

			// A run that this one started belongs to the same factory.
			runs := cluster.NewRunStateStore()
			runs.SetRecord(cluster.RunRecord{RunID: task.RunID})
			runs.SetRecord(cluster.RunRecord{RunID: "run_child", ParentRunID: task.RunID})
			if fac, bench, err := runOrigin(ctx, pool, runs, "run_child"); err != nil || fac != "fac_pb" || bench == want {
				t.Errorf("origin %q %v %v", fac, bench, err)
			}
		}
	}
	if _, _, err := runOrigin(ctx, pool, cluster.NewRunStateStore(), "run_gone"); err == nil {
		t.Error("an unknown run has an origin")
	}
}
