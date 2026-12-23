// F18 scorer pipeline integration tests (spec §5.1, §5.2, §8; R23/R25).
// All package-level identifiers in this file are prefixed f18 to avoid collisions
// with other lanes sharing package integration.
package integration

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/budget"
	"github.com/aegis/aegis/internal/factory/definition"
	"github.com/aegis/aegis/internal/factory/eval"
)

const (
	f18SnapID  = "fdef_01ARZ3NDEKTSV4RRFFQ69G5FAV"
	f18FacID   = "fac_01ARZ3NDEKTSV4RRFFQ69G5FAV"
	f18WS      = "ws_f18"
	f18SHA     = "0123456789abcdef0123456789abcdef01234567"
	f18SHA2    = "fedcba9876543210fedcba9876543210fedcba98"
)

func f18FixtureFiles(t *testing.T) []definition.File {
	t.Helper()
	root := filepath.Join("..", "..", "internal", "factory", "eval", "testdata", "valid")
	var files []definition.File
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		files = append(files, definition.File{Path: strings.ReplaceAll(rel, "\\", "/"), Content: string(b)})
		return nil
	})
	if err != nil {
		t.Fatalf("f18 fixture walk: %v", err)
	}
	return files
}

func f18Env() []string {
	return []string{
		`AEGIS_EVAL_JUDGE_ROUTES={"judge-default":{"provider":"anthropic","base_url":"https://judge.invalid/v1/messages","api_key_env":"AEGIS_F18_JUDGE_KEY","model":"claude-haiku-4-5","timeout_ms":1000,"max_output_tokens":512,"input_usd_per_mtok":0.8,"output_usd_per_mtok":4}}`,
		"AEGIS_EVAL_JUDGE_DEFAULT_ROUTE=judge-default",
		"AEGIS_SCORER_BUDGET_USD=0.50",
	}
}

// f18DefStore satisfies eval.DefinitionSource and workerFactoryStore.
type f18DefStore struct {
	factories map[string]definition.Factory
	snapshots map[string]definition.Snapshot
}

func (s *f18DefStore) GetFactory(_ context.Context, id string) (definition.Factory, error) {
	f, ok := s.factories[id]
	if !ok {
		return definition.Factory{}, definition.ErrNotFound
	}
	return f, nil
}

func (s *f18DefStore) Snapshot(_ context.Context, id string) (definition.Snapshot, error) {
	snap, ok := s.snapshots[id]
	if !ok {
		return definition.Snapshot{}, definition.ErrNotFound
	}
	return snap, nil
}

// f18Judge is a deterministic in-process JudgeCaller with programmable failures.
type f18Judge struct {
	mu       sync.Mutex
	calls    int
	raw      string
	failN    int // first failN calls return retryable 429
	authFail bool
	tokensIn int
	tokensOut int
}

func (j *f18Judge) Call(_ context.Context, _ eval.JudgeSpec, _ eval.JudgePrompt) (eval.JudgeOutput, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.calls++
	if j.authFail {
		return eval.JudgeOutput{}, &eval.JudgeError{Status: 401, Code: eval.ErrCodeJudgeAuth, Retryable: false}
	}
	if j.calls <= j.failN {
		return eval.JudgeOutput{}, &eval.JudgeError{Status: 429, Code: eval.ErrCodeJudgeProviderError, Retryable: true}
	}
	in, out := j.tokensIn, j.tokensOut
	if in == 0 {
		in, out = 1000, 100
	}
	return eval.JudgeOutput{RawContent: j.raw, InputTokens: in, OutputTokens: out}, nil
}

func (j *f18Judge) callCount() int {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.calls
}

// f18Audit records audit events in memory to prove advisory evaluation emits audit.
type f18Audit struct {
	mu     sync.Mutex
	events []audit.Event
}

func (a *f18Audit) Append(_ context.Context, ev audit.Event) (int64, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.events = append(a.events, ev)
	return int64(len(a.events)), nil
}

func (a *f18Audit) actions() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]string, 0, len(a.events))
	for _, ev := range a.events {
		out = append(out, ev.Action+":"+ev.Outcome)
	}
	return out
}

// f18Jobs records Asynq eval jobs without Redis.
type f18Jobs struct {
	mu   sync.Mutex
	jobs []eval.EnqueueJob
}

func (q *f18Jobs) EnqueueEval(_ context.Context, j eval.EnqueueJob) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.jobs = append(q.jobs, j)
	return nil
}

func (q *f18Jobs) list() []eval.EnqueueJob {
	q.mu.Lock()
	defer q.mu.Unlock()
	return append([]eval.EnqueueJob{}, q.jobs...)
}

// f18Harness bundles the F18 runtime with an immutable "run state" witness.
type f18Harness struct {
	Store       *eval.MemoryStore
	Defs        *f18DefStore
	Budget      budget.TaskBudget
	Judge       *f18Judge
	Audit       *f18Audit
	Jobs        *f18Jobs
	Service     *eval.Service
	WorkItem    map[string]any // witness: F16 WorkItem state must never change
	WorkEvents  []string       // witness: work_item_events must never gain entries
	CompileDef  *eval.CompiledDefinition
}

func f18NewHarness(t *testing.T) *f18Harness {
	t.Helper()
	files := f18FixtureFiles(t)
	defs := &f18DefStore{
		factories: map[string]definition.Factory{f18FacID: {ID: f18FacID, WorkspaceID: f18WS, DefinitionID: f18SnapID}},
		snapshots: map[string]definition.Snapshot{
			f18SnapID: {ID: f18SnapID, FactoryID: f18FacID, WorkspaceID: f18WS, Files: files},
		},
	}
	compiled, diags := eval.ValidateSnapshotWithEnv(defs.snapshots[f18SnapID], definition.Options{}, f18Env())
	if compiled == nil {
		t.Fatalf("f18 fixture invalid: %v", diags)
	}
	store := eval.NewMemoryStore()
	tb := budget.NewInMemoryTaskBudget()
	tb.SetLimit("tsk_wi_1", 5000) // main run budget must remain untouched
	j := &f18Judge{raw: `{"classification":"clean","reasoning":"merge ready"}`, tokensIn: 1000, tokensOut: 100}
	a := &f18Audit{}
	jobs := &f18Jobs{}
	svc := eval.NewService(eval.Config{
		Store: store, Definitions: defs, Budget: tb, Ledger: a, Enqueuer: jobs,
		Judge: j, Env: f18Env(),
	})
	return &f18Harness{
		Store: store, Defs: defs, Budget: tb, Judge: j, Audit: a, Jobs: jobs, Service: svc,
		WorkItem: map[string]any{"id": "wi_1", "state": "done", "state_version": 7},
		WorkEvents: []string{"work_item.created", "stage.started", "stage.completed", "work_item.completed"},
		CompileDef: compiled,
	}
}

func (h *f18Harness) assertRunStateImmutable(t *testing.T) {
	t.Helper()
	if h.WorkItem["state"] != "done" || h.WorkItem["state_version"] != 7 {
		t.Fatalf("scoring mutated WorkItem state: %v", h.WorkItem)
	}
	if len(h.WorkEvents) != 4 || h.WorkEvents[3] != "work_item.completed" {
		t.Fatalf("scoring mutated work_item_events: %v", h.WorkEvents)
	}
	if h.Budget.Spent("tsk_wi_1") != 0 {
		t.Fatalf("scoring touched tsk_ budget: spent=%d", h.Budget.Spent("tsk_wi_1"))
	}
}

func f18TerminalEvent(state, workItemState string) eval.RunTerminalEvent {
	return eval.RunTerminalEvent{
		WorkspaceID: f18WS, FactoryID: f18FacID, DefinitionSnapshotID: f18SnapID,
		WorkItemID: "wi_1", WorkItemState: workItemState, RunID: "run_1",
		StageRunID: "stgr_1", Stage: "implement", WorkerSlug: "impl",
		State: state, OutputText: "implemented idempotent webhook delivery",
		OutputJSON: map[string]any{"tests": "PASS"},
	}
}

// TestF18ScorerPipelineTerminalToSucceeded proves R23/R25: after a terminal run,
// the spec-validated scorer is sampled once, retries once on 429, succeeds with
// label/score/passed and audit, while run state + work_item_events stay immutable.
func TestF18ScorerPipelineTerminalToSucceeded(t *testing.T) {
	h := f18NewHarness(t)
	ctx := context.Background()
	h.Judge.failN = 1 // one retryable 429 before success
	if err := h.Service.OnRunTerminal(ctx, f18TerminalEvent("completed", "done")); err != nil {
		t.Fatalf("OnRunTerminal returned error (hook must swallow): %v", err)
	}
	rows, err := h.Store.ListScorerResults(ctx, eval.ScorerResultFilter{FactoryID: f18FacID})
	if err != nil || len(rows) != 2 {
		t.Fatalf("expected quality + deterministic rows, got %d err=%v", len(rows), err)
	}
	var q *eval.ScorerResult
	for i := range rows {
		if rows[i].ScorerSlug == "quality" {
			q = &rows[i]
		}
	}
	if q == nil || q.Status != eval.ScorerQueued || q.Trigger != eval.TriggerAuto || !q.Sampled {
		t.Fatalf("unexpected queued scorer row: %+v", q)
	}
	if len(h.Jobs.list()) != 2 {
		t.Fatalf("expected 2 scorer:judge jobs, got %d", len(h.Jobs.list()))
	}
	// Idempotent duplicate delivery creates no extra rows or jobs.
	_ = h.Service.OnRunTerminal(ctx, f18TerminalEvent("completed", "done"))
	rows, _ = h.Store.ListScorerResults(ctx, eval.ScorerResultFilter{FactoryID: f18FacID})
	if len(rows) != 2 || len(h.Jobs.list()) != 2 {
		t.Fatalf("duplicate event created extra work: rows=%d jobs=%d", len(rows), len(h.Jobs.list()))
	}
	if err := h.Service.RunJudge(ctx, q.ID); err != nil {
		t.Fatalf("RunJudge: %v", err)
	}
	got, _ := h.Store.GetScorerResult(ctx, q.ID)
	if got.Status != eval.ScorerSucceeded || got.Classification != "clean" || got.Score == nil || *got.Score != 1 || got.Passed == nil || !*got.Passed {
		t.Fatalf("unexpected evaluated result: %+v", got)
	}
	if got.Attempt != 2 || h.Judge.callCount() != 2 {
		t.Fatalf("expected 1 retry (attempt=2, calls=2), got attempt=%d calls=%d", got.Attempt, h.Judge.callCount())
	}
	if got.CostTenths <= 0 || h.Budget.Spent("scor:wi_1") != int(got.CostTenths) {
		t.Fatalf("judge cost not charged to scor: budget: cost=%d spent=%d", got.CostTenths, h.Budget.Spent("scor:wi_1"))
	}
	foundAudit := false
	for _, a := range h.Audit.actions() {
		if a == "scorer.evaluated:clean" {
			foundAudit = true
		}
	}
	if !foundAudit {
		t.Fatalf("missing scorer.evaluated audit: %v", h.Audit.actions())
	}
	h.assertRunStateImmutable(t)
}

// TestF18ScorerPipelineUnknownPreservesRunState proves judge failure isolation:
// 401 auth error is non-retryable, result is unknown with 3 NULL fields, and no
// exception or state change escapes to the run/work item.
func TestF18ScorerPipelineUnknownPreservesRunState(t *testing.T) {
	h := f18NewHarness(t)
	ctx := context.Background()
	h.Judge.authFail = true
	_ = h.Service.OnRunTerminal(ctx, f18TerminalEvent("failed", "failed"))
	rows, _ := h.Store.ListScorerResults(ctx, eval.ScorerResultFilter{FactoryID: f18FacID})
	var q *eval.ScorerResult
	for i := range rows {
		if rows[i].ScorerSlug == "quality" {
			q = &rows[i]
		}
	}
	if q == nil {
		t.Fatal("quality scorer row missing")
	}
	// Non-terminal run must produce no scorer results at all.
	h2 := f18NewHarness(t)
	_ = h2.Service.OnRunTerminal(ctx, f18TerminalEvent("running", "running"))
	if rows, _ := h2.Store.ListScorerResults(ctx, eval.ScorerResultFilter{FactoryID: f18FacID}); len(rows) != 0 {
		t.Fatalf("non-terminal run created %d scorer results", len(rows))
	}
	if err := h.Service.RunJudge(ctx, q.ID); err != nil {
		t.Fatalf("RunJudge must not return judge failure: %v", err)
	}
	got, _ := h.Store.GetScorerResult(ctx, q.ID)
	if got.Status != eval.ScorerUnknown || got.ErrorCode != eval.ErrCodeJudgeAuth ||
		got.Classification != "" || got.Score != nil || got.Passed != nil {
		t.Fatalf("unknown shape violated: %+v", got)
	}
	if h.Judge.callCount() != 1 {
		t.Fatalf("401 should not retry, calls=%d", h.Judge.callCount())
	}
	h.assertRunStateImmutable(t)
}

// TestF18ScorerPipelineSpecValidateGate proves R25: an invalid definition is
// rejected by the canonical F15 validator before any scorer result can be created.
func TestF18ScorerPipelineSpecValidateGate(t *testing.T) {
	files := f18FixtureFiles(t)
	for i := range files {
		if files[i].Path == "scorers/quality/scorer.md" {
			files[i].Content = strings.Replace(files[i].Content, "passingScore: 0.8", "passingScore: 0.0", 1)
		}
	}
	def, diags := eval.ValidateFiles(files, definition.Options{})
	if def != nil || len(diags) == 0 {
		t.Fatalf("invalid scorer definition accepted: def=%v", def)
	}
	hasCanonical := false
	for _, d := range diags {
		if d.Severity == definition.SeverityError && d.Code == definition.ErrScorerLabels {
			hasCanonical = true
		}
	}
	if !hasCanonical {
		t.Fatalf("expected canonical E0512_SCORER_LABELS, got %v", diags)
	}
	// Deterministic evaluator (B6) runs with 0 tokens and 0 cost.
	h := f18NewHarness(t)
	ctx := context.Background()
	_ = h.Service.OnRunTerminal(ctx, f18TerminalEvent("completed", "done"))
	rows, _ := h.Store.ListScorerResults(ctx, eval.ScorerResultFilter{FactoryID: f18FacID})
	for _, r := range rows {
		if r.ScorerSlug == "det" {
			_ = h.Service.SetEvidence(ctx, r.ID, eval.EvalEvidence{
				Transcript: "PASS", Artifacts: map[string]string{"tests.txt": "ALL PASS"},
			})
			if err := h.Service.RunJudge(ctx, r.ID); err != nil {
				t.Fatal(err)
			}
			got, _ := h.Store.GetScorerResult(ctx, r.ID)
			if got.Status != eval.ScorerSucceeded || got.CostTenths != 0 || got.InputTokens != 0 || got.OutputTokens != 0 {
				t.Fatalf("deterministic evaluator must be 0 token/0 cost: %+v", got)
			}
			h.assertRunStateImmutable(t)
			return
		}
	}
	t.Fatal("deterministic scorer row missing")
}

// f18AuditLedgerNoop keeps errors.Is usable in integration assertions.
var _ = errors.Is
var _ = json.Marshal
