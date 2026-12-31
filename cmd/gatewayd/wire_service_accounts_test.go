package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hibiken/asynq"
	"github.com/jackc/pgx/v5/pgxpool"

	gateway "github.com/aegis/aegis/cmd/gateway"
	"github.com/aegis/aegis/internal/approval"
	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/authz"
	"github.com/aegis/aegis/internal/automation"
	"github.com/aegis/aegis/internal/budget"
	"github.com/aegis/aegis/internal/cluster"
	"github.com/aegis/aegis/internal/factory/definition"
	"github.com/aegis/aegis/internal/factory/spendlimit"
	"github.com/aegis/aegis/internal/factory/workitem"
	"github.com/aegis/aegis/internal/identity"
	"github.com/aegis/aegis/internal/pgpoolcfg"
	"github.com/aegis/aegis/internal/queue"
	"github.com/aegis/aegis/internal/router"
	"github.com/aegis/aegis/internal/serviceaccount"
	"github.com/aegis/aegis/internal/testutil"
)

type accountsFixture struct {
	t        *testing.T
	pool     *pgxpool.Pool
	accounts *serviceAccounts
	runs     *cluster.PostgresRunStore
	admin    auth.Principal
	ws, fac  string
	store    oneFactory
}

func newAccountsFixture(t *testing.T) *accountsFixture {
	dsn := os.Getenv("AEGIS_TEST_PG")
	if dsn == "" {
		t.Skip("set AEGIS_TEST_PG to run")
	}
	testutil.RequireSafeTestDSN(t, dsn)
	pool, err := pgxpool.New(context.Background(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	tag := fmt.Sprintf("%020d", time.Now().UnixNano())
	f := &accountsFixture{t: t, pool: pool, ws: "ws_sa_" + tag, fac: "fac_000000" + tag}
	f.admin = auth.Principal{ID: "usr_admin", Kind: auth.KindHuman, Workspaces: []string{f.ws}, Flags: []string{authz.AdminFlag}}
	f.exec(`INSERT INTO factories (id, workspace_id, name, alias, source, created_by) VALUES ($1, $2, 'x', 'xx', 'managed', 'usr_admin')`, f.fac, f.ws)
	db, err := cluster.NewPostgresRunStore(context.Background(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	f.runs = db
	spend := newFactorySpend(pool, budget.NewPostgresTaskBudgetWithPool(pool))
	f.accounts = newServiceAccounts(pool, spend, db)
	f.store = oneFactory{workitem.NewPostgresStore(pool), definition.Snapshot{ID: "fdef_sa", FactoryID: f.fac, WorkspaceID: f.ws, Files: []definition.File{
		{Path: "factory.yaml", Content: "schemaVersion: \"0.2.0\"\nname: sa\nrepositories:\n  - owner: acme\n    name: app\nworkerDefaults:\n  model: demo\nx-aegis:\n  budget:\n    maxUsdPerTask: 5.5\nblueprint:\n  worker: foreman\n  start:\n    to: spec\n  stages:\n    spec:\n      worker: impl\n      prompt: DO\n      to: end\n"},
		{Path: "workers/foreman/worker.md", Content: "---\nworkerRole: foreman\n---\n\nForeman.\n"},
		{Path: "workers/impl/worker.md", Content: "---\nworkerRole: custom\n---\n\nImplementer.\n"},
	}}}
	return f
}

func (f *accountsFixture) exec(sql string, args ...any) {
	f.t.Helper()
	if _, err := f.pool.Exec(context.Background(), sql, args...); err != nil {
		f.t.Fatal(err)
	}
}

func (f *accountsFixture) account(req serviceaccount.CreateRequest) (serviceaccount.Account, string) {
	f.t.Helper()
	req.WorkspaceID = f.ws
	req.Token = &serviceaccount.TokenRequest{Name: "t"}
	a, tok, err := f.accounts.store.Create(context.Background(), f.admin, req)
	if err != nil {
		f.t.Fatal(err)
	}
	return a, tok.Secret
}

func (f *accountsFixture) setState(id, state string) {
	f.t.Helper()
	if _, err := f.accounts.store.Update(context.Background(), f.admin, id, serviceaccount.UpdateRequest{State: state}); err != nil {
		f.t.Fatal(err)
	}
}

func (f *accountsFixture) items(enq queue.Enqueuer) *workitem.Service {
	return workitem.NewService(f.accounts.bind(workitem.Config{Store: f.store, Factory: f.store, Enqueuer: f.accounts.spend.gate(enq),
		RunRecorder: func(runID, taskID, ws, lane, _, by string) {
			f.runs.SetRecord(cluster.RunRecord{RunID: runID, TaskID: taskID, WorkspaceID: ws, Status: cluster.RunQueued, StartedBy: by})
		}}))
}

func (f *accountsFixture) scheduled(svc *workitem.Service, key string) workitem.WorkItem {
	f.t.Helper()
	err := f20CronCreate(svc)(context.Background(), automation.FactoryAutomation{ID: "auto_x", FactoryID: f.fac, WorkspaceID: f.ws, Prompt: "p"}, f.ws+key, time.Now())
	if err != nil {
		f.t.Fatal(err)
	}
	list, _, err := svc.List(context.Background(), f.fac, "", "", "", 1)
	if err != nil || len(list) == 0 {
		f.t.Fatal(list, err)
	}
	wi, _ := svc.Get(context.Background(), list[0].ID)
	return wi
}

func (f *accountsFixture) spent(principal string) (n int64) {
	f.t.Helper()
	if err := f.pool.QueryRow(context.Background(), `SELECT COALESCE(SUM(spent_cents), 0) FROM task_budget WHERE task_id LIKE $1`,
		"spendlimit:"+f.ws+":"+principal+":%").Scan(&n); err != nil {
		f.t.Fatal(err)
	}
	return n
}

// The scheduled work of a factory runs as the account it names, its cost counts
// there, and once the account is revoked nothing runs, wherever the work waits.
func TestScheduledWorkRunsAsTheAccountOfItsFactory(t *testing.T) {
	f := newAccountsFixture(t)
	ctx := t.Context()
	task := &sentTask{}
	svc := f.items(task)

	// Without an account everything stays as it was.
	wi := f.scheduled(svc, "a")
	if err := svc.Advance(ctx, wi.ID); err != nil || wi.CreatedBy != "usr_automation" || task.PrincipalID != "usr_automation" {
		t.Fatalf("%+v %v", wi, err)
	}

	limit := 1.0
	acc, _ := f.account(serviceaccount.CreateRequest{Name: "nightly", SpendLimitUSD: &limit})
	if _, err := f.accounts.store.Assign(ctx, f.admin, serviceaccount.Assignment{TargetKind: "factory", TargetID: f.fac, AccountID: acc.ID}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(5 * time.Millisecond)
	wi = f.scheduled(svc, "b")
	if err := svc.Advance(ctx, wi.ID); err != nil || wi.CreatedBy != acc.ID || task.PrincipalID != acc.ID {
		t.Fatalf("%+v %v", wi, err)
	}
	if err := f.accounts.guard(ctx, task.PrincipalID); err != nil {
		t.Fatal(err)
	}
	// Its run and a run below it.
	f.runs.SetRecord(cluster.RunRecord{RunID: task.RunID + "c", TaskID: "tsk_c", WorkspaceID: f.ws, Status: cluster.RunRunning, StartedBy: "agt_x", ParentRunID: task.RunID})
	f.accounts.spend.record(task.RunID, 0.3)
	f.accounts.spend.record(task.RunID+"c", 0.8)
	if got := f.spent(acc.ID); got != 1100 {
		t.Errorf("the account spent %d", got)
	}
	if got := f.spent("usr_automation"); got != 0 {
		t.Errorf("the shared identity spent %d", got)
	}
	if err := f.accounts.spend.checker.Check(ctx, f.ws, acc.ID, 0); !errors.Is(err, spendlimit.ErrSpendLimitExceeded) {
		t.Errorf("over its limit: %v", err)
	}
	if _, err := f.accounts.spend.gate(task).Enqueue(ctx, queue.DispatchTask{WorkspaceID: f.ws, PrincipalID: acc.ID}); !errors.Is(err, spendlimit.ErrSpendLimitExceeded) {
		t.Errorf("the gate let it through: %v", err)
	}

	// One item waits in the queue for a node, the other has not started.
	time.Sleep(5 * time.Millisecond)
	fresh := f.scheduled(svc, "c")
	f.setState(acc.ID, serviceaccount.StateRevoked)
	handler := queue.NewDispatchHandler(nil, nil).WithPrincipalGuard(f.accounts.guard)
	var gaveUp error
	handler.WithGiveUp(func(_ context.Context, _ queue.DispatchTask, why error) { gaveUp = why })
	payload, _ := json.Marshal(task.DispatchTask)
	if err := handler.ProcessTask(ctx, asynq.NewTask(queue.TypeName, payload)); !errors.Is(err, asynq.SkipRetry) || !strings.Contains(fmt.Sprint(gaveUp), "service_account_revoked") {
		t.Fatalf("a queued run of a revoked account: %v, %v", err, gaveUp)
	}
	if err := svc.OnRunTerminal(ctx, task.RunID, "FAILED", "", nil, "", gaveUp.Error()); err != nil {
		t.Fatal(err)
	}
	sent := task.RunID
	if err := svc.Advance(ctx, fresh.ID); err != nil {
		t.Fatal(err)
	}
	if task.RunID != sent {
		t.Error("work of a revoked account was sent")
	}
	for _, id := range []string{wi.ID, fresh.ID} {
		got, _ := svc.Get(ctx, id)
		events, _, _ := svc.Events(ctx, id, 0, 200, "work_item.transition")
		if got.State != workitem.StateBlocked || events[len(events)-1].Payload["reason"] != "service_account_revoked" {
			t.Errorf("%s is %s: %v", id, got.State, events[len(events)-1].Payload)
		}
	}
}

// An account that cannot be checked costs a run no attempt.
func TestARunWaitsWhileItsAccountCannotBeChecked(t *testing.T) {
	h := queue.NewDispatchHandler(nil, nil).WithPrincipalGuard(func(context.Context, string) error {
		return fmt.Errorf("%w: no database", queue.ErrPrincipalUnchecked)
	})
	payload, _ := json.Marshal(queue.DispatchTask{RunID: "run_x", PrincipalID: "svc_x", EnqueuedAt: time.Now()})
	err := h.ProcessTask(t.Context(), asynq.NewTask(queue.TypeName, payload))
	if err == nil || queue.CountsAsFailure(err) || errors.Is(err, asynq.SkipRetry) {
		t.Fatal(err)
	}
}

// Workspace automations: the blocked one shows why and does not hold up the rest.
func TestAWorkspaceAutomationRunsAsItsAccount(t *testing.T) {
	f := newAccountsFixture(t)
	ctx := t.Context()
	store := automation.NewPostgresAutomationStoreWithPool(f.pool)
	acc, _ := f.account(serviceaccount.CreateRequest{Name: "cron"})
	f.exec(`UPDATE automations SET enabled = FALSE WHERE workspace_id LIKE 'ws_sa_%'`)
	t.Cleanup(func() {
		_, _ = f.pool.Exec(context.Background(), `DELETE FROM automations WHERE workspace_id = $1`, f.ws)
	})
	for _, id := range []string{"a1" + f.ws, "a2" + f.ws} {
		if err := store.Create(ctx, automation.Automation{ID: id, WorkspaceID: f.ws, Enabled: true, CreatedAt: time.Now(),
			Trigger:  automation.Trigger{Kind: automation.TriggerInterval, IntervalSeconds: 1},
			Template: automation.TaskTemplate{WorkspaceID: f.ws, PrincipalID: "usr_a", Prompt: "p"}}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.accounts.store.Assign(ctx, f.admin, serviceaccount.Assignment{TargetKind: "automation", TargetID: "a1" + f.ws, AccountID: acc.ID}); err != nil {
		t.Fatal(err)
	}
	var by []string
	enq := f.accounts.enqueuer(enqueueFunc(func(d queue.DispatchTask) { by = append(by, d.PrincipalID) }))
	n := 0
	id := func() string { n++; return fmt.Sprint(f.ws, n) }
	if _, err := automation.Tick(ctx, store, enq, nil, id, time.Now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if slices.Sort(by); !slices.Equal(by, []string{acc.ID, "usr_a"}) {
		t.Fatalf("ran as %v", by)
	}
	for i := 1; i <= 2; i++ {
		f.accounts.spend.record(fmt.Sprint("run_", f.ws, i), 0.5)
	}
	if got := f.spent(acc.ID); got != 500 {
		t.Errorf("spent %d", got)
	}
	f.setState(acc.ID, serviceaccount.StateDisabled)
	by = nil
	if _, err := automation.Tick(ctx, store, enq, nil, id, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(by, []string{"usr_a"}) {
		t.Errorf("ran as %v", by)
	}
	var status, why string
	if err := f.pool.QueryRow(ctx, `SELECT last_status, last_error FROM automations WHERE id = $1`, "a1"+f.ws).Scan(&status, &why); err != nil || status != "blocked" || !strings.Contains(why, "service_account_disabled") {
		t.Errorf("%s %s %v", status, why, err)
	}
}

type enqueueFunc func(queue.DispatchTask)

func (f enqueueFunc) Enqueue(_ context.Context, t queue.DispatchTask) (string, error) {
	f(t)
	return "1", nil
}

// Over the real routes: what a token opens, and what it never does.
func TestServiceAccountTokensOverHTTP(t *testing.T) {
	f := newAccountsFixture(t)
	ctx := t.Context()
	t.Setenv("AEGIS_DEV_AUTH", "1")
	tokens := router.NewRunTokens([]byte("0123456789012345678901234567890123"), f.runs)
	tokens.Accounts = f.accounts.store.Principal
	items := f.items(&sentTask{})
	var queued []queue.DispatchTask
	guard := func(queue.Enqueuer) queue.Enqueuer {
		return f.accounts.enqueuer(enqueueFunc(func(d queue.DispatchTask) { queued = append(queued, d) }))
	}
	app := gateway.NewApp(gateway.Config{RunStore: f.runs, ServiceAccounts: f.accounts.store, GuardEnqueuer: guard, RunTokens: tokens,
		WorkItemService: items, ApprovalStore: approval.NewPostgresApprovalStoreWithDB(pgpoolcfg.OpenSharedSQLDB(f.pool))})
	router.RegisterServiceAccountRoutes(app.API, f.accounts.store, nil)
	router.SetAdminPrincipalStore(identity.NewPostgresPrincipalStoreWithDB(pgpoolcfg.OpenSharedSQLDB(f.pool)))
	t.Cleanup(func() { router.SetAdminPrincipalStore(nil) })
	human := func(p auth.Principal) string {
		p.ExpiresAt = time.Now().Add(time.Hour)
		tok, err := app.IDP.(*auth.MockProvider).Issue(p)
		if err != nil {
			t.Fatal(err)
		}
		return tok
	}
	call := func(token, method, path, body string) (int, map[string]any) {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Idempotency-Key", fmt.Sprint(time.Now().UnixNano()))
		res, err := app.App.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(res.Body)
		var out map[string]any
		_ = json.Unmarshal(b, &out)
		return res.StatusCode, out
	}
	want := func(token, method, path, body string, code int) map[string]any {
		t.Helper()
		got, out := call(token, method, path, body)
		if got != code {
			t.Errorf("%s %s: %d %v, want %d", method, path, got, out, code)
		}
		return out
	}
	admin := human(f.admin)

	// One call makes the account and its token (what `aegis connect` needs).
	made := want(admin, "POST", "/api/v1/service-accounts", `{"name":"laptop","scopes":["run.read","run.write","work_item.read"],"token":{"name":"laptop"}}`, 201)
	token := made["token"].(map[string]any)
	secret, tokenID := token["token"].(string), token["id"].(string)
	id := made["account"].(map[string]any)["id"].(string)
	if exp, _ := time.Parse(time.RFC3339, token["expires_at"].(string)); exp.Sub(time.Now()).Round(24*time.Hour) != 90*24*time.Hour {
		t.Errorf("expires %v", exp)
	}
	var plain int
	if err := f.pool.QueryRow(ctx, `SELECT COUNT(*) FROM service_account_tokens t WHERE t::text LIKE '%' || $1 || '%'`, secret).Scan(&plain); err != nil || plain != 0 {
		t.Errorf("the token is stored in clear: %d %v", plain, err)
	}

	if me := want(secret, "GET", "/api/v1/me", "", 200); me["id"] != id || me["kind"] != "agent" {
		t.Errorf("me = %v", me)
	}
	want(secret, "GET", "/api/v1/runs", "", 200)
	started := want(secret, "POST", "/api/v1/runs", fmt.Sprintf(`{"workspace_id":%q,"prompt":"hi","principal_id":"usr_admin"}`, f.ws), 202)
	if len(queued) != 1 || queued[0].PrincipalID != id {
		t.Fatalf("queued %+v", queued)
	}
	f.accounts.spend.record(started["run_id"].(string), 0.2)
	if got := f.spent(id); got != 200 {
		t.Errorf("spent %d", got)
	}

	// The other workspace.
	f.runs.SetRecord(cluster.RunRecord{RunID: "run_other" + f.ws, TaskID: "tsk_o", WorkspaceID: "ws_other", Status: cluster.RunRunning, StartedBy: "usr_z"})
	if out := want(secret, "GET", "/api/v1/runs/run_other"+f.ws, "", 200); out["status"] != "UNKNOWN" {
		t.Errorf("a run of another workspace: %v", out)
	}
	want(secret, "POST", "/api/v1/runs", `{"workspace_id":"ws_other","prompt":"hi"}`, 403)

	// Never admin, never approving, never making accounts or tokens; and no route
	// that nobody thought about.
	for _, r := range [][2]string{
		{"GET", "/service-accounts"}, {"POST", "/service-accounts"}, {"PUT", "/service-accounts/assignments"}, {"PATCH", "/service-accounts/" + id},
		{"POST", "/service-accounts/" + id + "/tokens"}, {"POST", "/service-accounts/" + id + "/tokens/" + tokenID + "/rotate"},
		{"GET", "/principals"}, {"POST", "/principals/" + id + "/flags"}, {"POST", "/principals/" + id + "/delegate"},
		{"GET", "/approvals"}, {"POST", "/approvals"}, {"POST", "/approvals/apr_1/decision"}, {"GET", "/audit"},
		{"POST", "/runs/run_1/cancel"}, {"POST", "/factories"}, {"POST", "/automations"}, {"POST", "/factories/" + f.fac + "/work-items"},
	} {
		if out := want(secret, r[0], "/api/v1"+r[1], `{}`, 403); out["error"] != "scope_denied" {
			t.Errorf("%v: %v", r, out)
		}
	}
	// A flag that an admin sets on the principal does not reach the token.
	f.exec(`UPDATE principals SET flags = '["agent.admin.console","*"]' WHERE principal_id = $1`, id)
	want(secret, "GET", "/api/v1/principals", "", 403)

	// The MCP tools follow the same scopes, for the token and for agents it started.
	list := want(secret, "POST", "/mcp", `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`, 200)
	if s := fmt.Sprint(list); !strings.Contains(s, "aegis_dispatch") || strings.Contains(s, "aegis_work_item_create") {
		t.Errorf("tools = %s", s)
	}
	want(secret, "POST", "/mcp/tools/aegis_work_item_create", `{}`, 403)
	runToken, err := tokens.Issue(started["run_id"].(string))
	if err != nil {
		t.Fatal(err)
	}
	want(runToken, "POST", "/mcp/tools/aegis_work_item_create", `{}`, 403)
	want(runToken, "POST", "/mcp/tools/aegis_list_runs", `{}`, 200)

	// What a creator cannot hand out, and who cannot create.
	for body, code := range map[string]int{
		`{"name":"x","scopes":["work_item.approve"]}`:                            403,
		`{"name":"x","scopes":["agent.admin.console"]}`:                          403,
		`{"name":"x","scopes":["*"]}`:                                            403,
		`{"name":"x","scopes":[],"token":{"expires_in_days":366}}`:               400,
		`{"name":"laptop","scopes":[]}`:                                          409,
		fmt.Sprintf(`{"name":"x","scopes":["run.read"],"factory_id":%q}`, f.fac): 400,
		`{"name":"x","scopes":[],"factory_id":"fac_gone"}`:                       400,
	} {
		want(admin, "POST", "/api/v1/service-accounts", body, code)
	}
	member := auth.Principal{ID: "usr_m", Kind: auth.KindHuman, Workspaces: []string{f.ws}, Flags: []string{"run.read"}}
	want(human(member), "POST", "/api/v1/service-accounts", `{"name":"x"}`, 403)
	robot := auth.Principal{ID: "agt_r", Kind: auth.KindAgent, Workspaces: []string{f.ws}, Flags: []string{authz.AdminFlag}}
	want(human(robot), "POST", "/api/v1/service-accounts", `{"name":"x"}`, 403)
	if _, _, err := f.accounts.store.Create(ctx, member, serviceaccount.CreateRequest{WorkspaceID: f.ws, Name: "x", Scopes: []string{"run.write"}}); !errors.Is(err, serviceaccount.ErrForbidden) {
		t.Errorf("a scope beyond the creator's: %v", err)
	}
	other := auth.Principal{ID: "usr_o", Kind: auth.KindHuman, Workspaces: []string{"ws_other"}, Flags: []string{"run.read"}}
	if _, err := f.accounts.store.CreateToken(ctx, other, id, serviceaccount.TokenRequest{}); !errors.Is(err, serviceaccount.ErrForbidden) {
		t.Errorf("a token for an account of another workspace: %v", err)
	}

	// An account of one factory reaches only that one.
	wi, _, err := items.Create(ctx, workitem.CreateInput{FactoryID: f.fac, Title: "a", Body: "b", BudgetUSD: 1, CreatedBy: "usr_a"})
	if err != nil {
		t.Fatal(err)
	}
	f.exec(`INSERT INTO factories (id, workspace_id, name, alias, source, created_by) VALUES ($1, $2, 'y', 'yy', 'managed', 'usr_admin')`, "fac_1"+f.fac[5:], f.ws)
	_, one := f.account(serviceaccount.CreateRequest{Name: "one", FactoryID: "fac_1" + f.fac[5:], Scopes: []string{"work_item.read", "work_item.write", "factory.read"}})
	_, same := f.account(serviceaccount.CreateRequest{Name: "same", FactoryID: f.fac, Scopes: []string{"work_item.read"}})
	want(one, "GET", "/api/v1/work-items/"+wi.ID, "", 403)
	want(same, "GET", "/api/v1/work-items/"+wi.ID, "", 200)
	want(one, "GET", "/api/v1/factories/"+f.fac+"/work-items", "", 403)
	want(one, "POST", "/mcp/tools/aegis_work_item_get", fmt.Sprintf(`{"work_item_id":%q}`, wi.ID), 403)

	// Rotation, expiry, revocation.
	rotated := want(admin, "POST", "/api/v1/service-accounts/"+id+"/tokens/"+tokenID+"/rotate", "", 201)
	want(secret, "GET", "/api/v1/me", "", 401)
	secret = rotated["token"].(string)
	want(secret, "GET", "/api/v1/me", "", 200)
	f.exec(`UPDATE service_account_tokens SET expires_at = NOW() - INTERVAL '1 second' WHERE id = $1`, rotated["id"])
	want(secret, "GET", "/api/v1/me", "", 401)
	second := want(admin, "POST", "/api/v1/service-accounts/"+id+"/tokens", `{"name":"b"}`, 201)["token"].(string)
	want(second, "GET", "/api/v1/me", "", 200)
	want(admin, "POST", "/api/v1/principals/"+id+"/suspend", `{}`, 200)
	want(second, "GET", "/api/v1/me", "", 401)
	want(admin, "POST", "/api/v1/principals/"+id+"/unsuspend", `{}`, 200)
	want(admin, "PATCH", "/api/v1/service-accounts/"+id, `{"state":"revoked"}`, 200)
	want(second, "GET", "/api/v1/me", "", 401)
	want(second, "POST", "/mcp", `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`, 401)
	want(runToken, "POST", "/mcp/tools/aegis_list_runs", `{}`, 401)
	want(admin, "PATCH", "/api/v1/service-accounts/"+id, `{"state":"active"}`, 409)
	want(admin, "POST", "/api/v1/service-accounts/"+id+"/tokens", `{}`, 409)

	// Guessing is slowed down, for tokens of accounts only.
	for range 130 {
		call("asa_guess", "GET", "/api/v1/me", "")
	}
	want("asa_guess", "GET", "/api/v1/me", "", http.StatusTooManyRequests)
	want(admin, "GET", "/api/v1/me", "", 200)
}
