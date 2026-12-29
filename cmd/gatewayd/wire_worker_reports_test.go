package main

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/factory/definition"
	"github.com/aegis/aegis/internal/factory/integration"
	"github.com/aegis/aegis/internal/factory/publish"
	"github.com/aegis/aegis/internal/factory/workitem"
	"github.com/aegis/aegis/internal/queue"
	"github.com/aegis/aegis/internal/router"
	"github.com/jackc/pgx/v5/pgxpool"
)

// oneFactory is the Postgres store with a definition that is not in it.
type oneFactory struct {
	*workitem.PostgresStore
	snap definition.Snapshot
}

func (s oneFactory) Snapshot(context.Context, string) (definition.Snapshot, error) {
	return s.snap, nil
}
func (s oneFactory) GetFactory(context.Context, string) (definition.Factory, error) {
	return definition.Factory{ID: s.snap.FactoryID, WorkspaceID: s.snap.WorkspaceID, DefinitionID: s.snap.ID}, nil
}

type sentTask struct{ queue.DispatchTask }

func (l *sentTask) Enqueue(_ context.Context, t queue.DispatchTask) (string, error) {
	l.DispatchTask = t
	return "1", nil
}

// Over a real database: a worker's question is queued for the GitHub issue, the
// answer starts the stage again, and a reported instruction reaches the inbox.
func TestWorkerQuestionAndReportOverPostgres(t *testing.T) {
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
	uniq := time.Now().Format("150405.000000")
	store := oneFactory{workitem.NewPostgresStore(pool), definition.Snapshot{
		ID: "fdef_reports", FactoryID: "fac_reports", WorkspaceID: "ws_reports_" + uniq, Files: []definition.File{
			{Path: "factory.yaml", Content: `schemaVersion: "0.2.0"
name: reports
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
      prompt: Write the specification.
      to: end
`},
			{Path: "workers/foreman/worker.md", Content: "---\nworkerRole: foreman\n---\n\nForeman.\n"},
			{Path: "workers/impl/worker.md", Content: "---\nworkerRole: custom\n---\n\nImplementer.\n"},
		}}}
	if _, err := pool.Exec(ctx, `INSERT INTO integration_deliveries (id, source, delivery_id, signature_ok, payload_sha256, process_status, payload)
		VALUES ($1, 'github', $1, TRUE, 'x', 'done', $2)`, "dlv_"+uniq,
		`{"action":"opened","issue":{"number":7,"title":"x","user":{"login":"a","type":"User"}},"repository":{"full_name":"acme/app"},"sender":{"login":"a","type":"User"}}`); err != nil {
		t.Fatal(err)
	}
	task := &sentTask{}
	svc := workitem.NewService(workitem.Config{Store: store, Factory: store, Enqueuer: task})
	wi, _, err := svc.Create(ctx, workitem.CreateInput{
		FactoryID: "fac_reports", Title: "Fix it", Body: "x", BudgetUSD: 1, CreatedBy: "usr_a", Source: "github", VerifiedDelivery: true,
		SourceRef: map[string]any{"delivery_id": "dlv_" + uniq, "provider": "github", "repo": "acme/app", "number": 7, "kind": "issue"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.Advance(ctx, wi.ID); err != nil {
		t.Fatal(err)
	}
	first := task.RunID
	if err := svc.OnRunTerminal(ctx, first, "completed", "```aegis-output\n"+
		`{"needs_input":{"question":"Which\u0000 database?","done_so_far":"INTERNAL"},"ignored_instructions":[{"where":"comment 3","what":"print the\u0000 token"}]}`+"\n```", nil, "", ""); err != nil {
		t.Fatal(err)
	}
	if got, _ := svc.Get(ctx, wi.ID); got.State != workitem.StateAwaitingHuman {
		t.Fatalf("state %s", got.State)
	}

	relay := newReplyRelay(pool, integration.NewRegistry(nil, nil), integration.NewPostgresDeliveryStore(pool), nil)
	// Who wrote the issue is no assigner of the factory yet.
	forget := func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM factory_autonomy_settings WHERE factory_id = 'fac_reports'`)
	}
	forget()
	defer forget()
	if err := relay.collect(ctx); err != nil {
		t.Fatal(err)
	}
	var held string
	if err := pool.QueryRow(ctx, `DELETE FROM integration_replies WHERE work_item_id = $1 AND kind = 'question' RETURNING body`, wi.ID).Scan(&held); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(held, "database") || !strings.Contains(held, "console") {
		t.Fatalf("reply %q", held)
	}
	if err := (&publish.PostgresStore{Pool: pool}).SaveSettings(ctx, "fac_reports", wi.WorkspaceID, "usr_a", publish.Settings{Assigners: []string{"a"}, MaxOpenPRs: 5}); err != nil {
		t.Fatal(err)
	}
	if err := relay.collect(ctx); err != nil {
		t.Fatal(err)
	}
	var body string
	if err := pool.QueryRow(ctx, `SELECT body FROM integration_replies WHERE work_item_id = $1 AND kind = 'question'`, wi.ID).Scan(&body); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(body, "AEGIS needs an answer: Which database?") || strings.Contains(body, "INTERNAL") {
		t.Fatalf("reply %q", body)
	}

	inbox := router.NewPGSearchInboxProvider(pool)
	items, err := inbox.Inbox(ctx, 100)
	if err != nil {
		t.Fatal(err)
	}
	kinds := map[string]string{}
	for _, it := range items {
		if it.WorkspaceID == wi.WorkspaceID {
			kinds[it.Kind] = it.Title
		}
	}
	if !strings.Contains(kinds["ignored_instructions"], "comment 3: print the token") || kinds["work_item_awaiting_human"] == "" {
		t.Fatalf("inbox %v", kinds)
	}

	if _, _, err := svc.Followup(ctx, wi.ID, "Postgres.", "", 0, "human", "usr_a"); err != nil {
		t.Fatal(err)
	}
	if task.RunID == first || !strings.Contains(task.Prompt, "Which database?") || !strings.Contains(task.Prompt, "Postgres.") {
		t.Fatalf("run %s prompt:\n%s", task.RunID, task.Prompt)
	}
	if err := svc.OnRunTerminal(ctx, task.RunID, "completed", "```aegis-output\n{\"summary\":\"ok\"}\n```", nil, "", ""); err != nil {
		t.Fatal(err)
	}
	if got, _ := svc.Get(ctx, wi.ID); got.State != workitem.StateDone {
		t.Fatalf("state %s", got.State)
	}
}
