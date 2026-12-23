// F18 scorer budget integration tests (spec §5.2 budget, §7, §8; R24).
package integration

import (
	"context"
	"strings"
	"testing"

	"github.com/aegis/aegis/internal/budget"
	"github.com/aegis/aegis/internal/factory/eval"
)

func f18InsertQueuedResult(t *testing.T, h *f18Harness, id, budgetTaskID, dedupe string) {
	t.Helper()
	_, _, err := h.Store.InsertScorerResult(context.Background(), eval.ScorerResult{
		ID: id, WorkspaceID: f18WS, FactoryID: f18FacID,
		DefinitionSnapshotID: f18SnapID, ScorerSlug: "quality",
		ScorerName: "Code Quality", ScorerSHA256: h.CompileDef.Scorers["quality"].SHA256,
		TargetKind: eval.TargetStage, SubjectKind: eval.SubjectRun, SubjectID: "run_1",
		WorkItemID: "wi_1", RunID: "run_1",
		Status: eval.ScorerQueued, BudgetTaskID: budgetTaskID,
		IsCurrent: true, DedupeKey: dedupe,
	})
	if err != nil {
		t.Fatalf("insert scorer result: %v", err)
	}
}

// TestF18ScorerBudgetExhaustedNoJudgeCall proves R24:
//   - SetLimit is applied once to "scor:" before any judge call;
//   - spent + 10 tenths safety margin blocks the judge call when exhausted;
//   - main "tsk_" budget is never touched.
func TestF18ScorerBudgetExhaustedNoJudgeCall(t *testing.T) {
	h := f18NewHarness(t)
	ctx := context.Background()
	// Small judge token spend: 1000 in @0.8/MTok + 100 out @4/MTok = 1.2 tenths → ceil 2 tenths.
	h.Judge.tokensIn, h.Judge.tokensOut = 1000, 100
	// Limit 25 tenths; safety margin 10 means a call is blocked when spent + 10 > 25.
	// Pre-spend 14 tenths so 14 + 10 = 24 <= 25 would pass, then charge to 16 so
	// 16 + 10 = 26 > 25 blocks the judge call.
	h.Budget.SetLimit("scor:wi_1", budget.TenthsFromUSD(0.025))
	for i := 0; i < 7; i++ {
		_ = h.Budget.TryCharge(ctx, "scor:wi_1", 2)
	}
	_ = h.Budget.TryCharge(ctx, "scor:wi_1", 2) // spent 16 tenths
	beforeCalls := h.Judge.callCount()
	id, _ := eval.NewID("scor_")
	f18InsertQueuedResult(t, h, id, "scor:wi_1", "manual|"+id)
	if err := h.Service.RunJudge(ctx, id); err != nil {
		t.Fatal(err)
	}
	got, _ := h.Store.GetScorerResult(ctx, id)
	if got.Status != eval.ScorerUnknown || got.ErrorCode != eval.ErrCodeBudgetExceeded {
		t.Fatalf("expected unknown/budget_exhausted, got %+v", got)
	}
	if got.Classification != "" || got.Score != nil || got.Passed != nil {
		t.Fatalf("unknown must have 3 NULL result fields: %+v", got)
	}
	if h.Judge.callCount() != beforeCalls {
		t.Fatalf("judge must not be called when budget exhausted: calls %d -> %d", beforeCalls, h.Judge.callCount())
	}
	if h.Budget.Spent("tsk_wi_1") != 0 {
		t.Fatalf("tsk_ budget touched: %d", h.Budget.Spent("tsk_wi_1"))
	}
	h.assertRunStateImmutable(t)
}

// TestF18ScorerBudgetRedeliverySingleCharge proves idempotency: redelivering the
// same scorer:judge job creates no duplicate row and charges the "scor:" budget once.
func TestF18ScorerBudgetRedeliverySingleCharge(t *testing.T) {
	h := f18NewHarness(t)
	ctx := context.Background()
	id, _ := eval.NewID("scor_")
	f18InsertQueuedResult(t, h, id, "scor:wi_1", "manual|"+id)
	for i := 0; i < 3; i++ {
		if err := h.Service.RunJudge(ctx, id); err != nil {
			t.Fatalf("redelivery %d: %v", i, err)
		}
	}
	got, _ := h.Store.GetScorerResult(ctx, id)
	if got.Status != eval.ScorerSucceeded {
		t.Fatalf("expected succeeded, got %+v", got)
	}
	if h.Judge.callCount() != 1 {
		t.Fatalf("expected exactly 1 judge call, got %d", h.Judge.callCount())
	}
	want := int(got.CostTenths)
	if h.Budget.Spent("scor:wi_1") != want || want <= 0 {
		t.Fatalf("expected exactly 1 charge of %d tenths, spent=%d", want, h.Budget.Spent("scor:wi_1"))
	}
	rows, _ := h.Store.ListScorerResults(ctx, eval.ScorerResultFilter{FactoryID: f18FacID, Current: f18BoolPtr(false)})
	if len(rows) != 1 {
		t.Fatalf("redelivery duplicated rows: %d", len(rows))
	}
	h.assertRunStateImmutable(t)
}

// TestF18ScorerBudgetPostCallExceedKeepsEvidence proves §7: if the post-call
// TryCharge exceeds the ceiling, the succeeded evidence is kept with
// budget_error='exceeded' and no further call can pass the pre-call guard.
func TestF18ScorerBudgetPostCallExceedKeepsEvidence(t *testing.T) {
	h := f18NewHarness(t)
	ctx := context.Background()
	// Allow the pre-call check (0 + 10 <= 1000) but make TryCharge fail by
	// pre-spending 995 tenths under a 1000-tenth limit; pre-call check uses a
	// separate wrapper budget with fixed spent so the call proceeds.
	h.Service.EnsureLimit("scor:wi_1", 1000)
	// Use a budget wrapper whose Spent returns 0 for the pre-call guard but
	// whose TryCharge enforces the real spent close to the ceiling.
	h.Service = eval.NewService(eval.Config{
		Store: h.Store, Definitions: h.Defs, Budget: &f18PostCallBudget{inner: h.Budget, limit: 1000},
		Ledger: h.Audit, Enqueuer: h.Jobs, Judge: h.Judge, Env: f18Env(),
	})
	id, _ := eval.NewID("scor_")
	f18InsertQueuedResult(t, h, id, "scor:wi_1", "manual|"+id)
	if err := h.Service.RunJudge(ctx, id); err != nil {
		t.Fatal(err)
	}
	got, _ := h.Store.GetScorerResult(ctx, id)
	// F18-F5: ErrBudgetExceeded fails closed as unknown + budget_error=exceeded (never succeeded).
	if got.Status != eval.ScorerUnknown || got.BudgetError != "exceeded" || got.ErrorCode != eval.ErrCodeBudgetExceeded {
		t.Fatalf("expected unknown + budget_error=exceeded, got %+v", got)
	}
	found := false
	for _, a := range h.Audit.actions() {
		if strings.HasPrefix(a, "scorer.budget_exceeded:") {
			found = true
		}
	}
	if !found {
		t.Fatalf("missing budget_exceeded audit: %v", h.Audit.actions())
	}
	// Subsequent call on the same budget is blocked with no provider call.
	calls := h.Judge.callCount()
	id2, _ := eval.NewID("scor_")
	f18InsertQueuedResult(t, h, id2, "scor:wi_1", "manual|"+id2)
	_ = h.Service.RunJudge(ctx, id2)
	next, _ := h.Store.GetScorerResult(ctx, id2)
	if next.Status != eval.ScorerUnknown || next.ErrorCode != eval.ErrCodeBudgetExceeded || h.Judge.callCount() != calls {
		t.Fatalf("post-exceed call not blocked: %+v calls=%d", next, h.Judge.callCount())
	}
	h.assertRunStateImmutable(t)
}

type f18PostCallBudget struct {
	inner   eval.TaskBudget
	limit   int
	blocked bool
}

func (b *f18PostCallBudget) SetLimit(taskID string, limit int) { b.inner.SetLimit(taskID, limit) }
func (b *f18PostCallBudget) Limit(taskID string) int           { return b.limit }
func (b *f18PostCallBudget) Spent(taskID string) int {
	if b.blocked {
		return b.limit // subsequent calls fail the pre-call spent+10 guard
	}
	return 0
}
func (b *f18PostCallBudget) TryCharge(_ context.Context, _ string, _ int) error {
	b.blocked = true
	return budget.ErrBudgetExceeded
}

func f18BoolPtr(b bool) *bool { return &b }
