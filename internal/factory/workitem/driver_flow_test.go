// driver_flow_test.go — the orchestration paths, asserted on where the work
// item ends up after the decision, not only on what was dispatched.
package workitem

import (
	"context"
	"strings"
	"testing"

	"github.com/aegis/aegis/internal/capability"
)

func flowFiles(stages string) map[string]string {
	files := wifBlueprintFiles()
	head, _, _ := strings.Cut(files["factory.yaml"], "  stages:\n")
	files["factory.yaml"] = head + "  stages:\n" + stages
	return files
}

type flow struct {
	*wifHarness
	t *testing.T
}

func newFlow(t *testing.T, files map[string]string) *flow {
	t.Helper()
	f := &flow{wifNewHarness(t, files), t}
	if err := f.svc.Advance(context.Background(), f.wi.ID); err != nil {
		t.Fatalf("advance: %v", err)
	}
	return f
}

// finish completes the live run with the given agent output.
func (f *flow) finish(output string) {
	f.t.Helper()
	runs := f.store.runsFor(f.wi.ID)
	if err := f.svc.OnRunTerminal(context.Background(), runs[len(runs)-1].RunID, "completed", output, nil, "", ""); err != nil {
		f.t.Fatalf("run terminal: %v", err)
	}
}

func (f *flow) decide(state capability.ApprovalState, reason string) {
	f.t.Helper()
	all := f.approvals.all()
	if len(all) == 0 {
		f.t.Fatal("no gate is open")
	}
	a := f.approvals.decide(all[len(all)-1].ID, state, "usr_bob", reason)
	if err := f.svc.OnGateApproval(context.Background(), a); err != nil {
		f.t.Fatalf("gate approval: %v", err)
	}
}

func (f *flow) expect(state, stage string) WorkItem {
	f.t.Helper()
	wi, err := f.svc.Get(context.Background(), f.wi.ID)
	if err != nil {
		f.t.Fatalf("get: %v", err)
	}
	if wi.State != state || wi.CurrentStage != stage {
		f.t.Fatalf("state/stage = %s/%s, want %s/%s", wi.State, wi.CurrentStage, state, stage)
	}
	return wi
}

func (f *flow) lastPrompt() string {
	tasks := f.enqueuer.recorded()
	return tasks[len(tasks)-1].Prompt
}

func advanceTo(target, index string) string {
	return wifDecision(`{"action":"advance","to":"` + target + `","rule_index":` + index + `}`)
}

// B2: a foreman turn must not replace the stage under consideration.
func TestForemanDecisionReachesTheChosenStage(t *testing.T) {
	f := newFlow(t, wifConditionalFiles())
	f.finish("")
	f.expect(StateRunning, "spec")
	f.finish(advanceTo("review", "1"))
	f.expect(StateRunning, "review")
}

// B3: a conditional gate is decided once, on the stage run it guards.
func TestConditionalGateOpensOnceAndAdvances(t *testing.T) {
	f := newFlow(t, flowFiles(`    spec:
      worker: foreman
      prompt: Write the specification.
      gates:
        risk_gate:
          when: the change is risky
          prompt: Approve?
      to: ship
    ship:
      worker: impl
      prompt: Ship it.
      to: end
`))
	f.finish("")
	f.finish(wifDecision(`{"action":"gate_open"}`))
	f.expect(StateAwaitingGate, "spec")
	f.decide(capability.ApprovalApproved, "")
	f.expect(StateRunning, "ship")
	if n := len(f.approvals.all()); n != 1 {
		t.Fatalf("approvals = %d, want 1", n)
	}
}

// B4: stages of a nested group are looked up in that group.
func TestNestedGroupRunsAllItsStages(t *testing.T) {
	f := newFlow(t, flowFiles(`    spec:
      worker: foreman
      prompt: Write the specification.
      to: build
    build:
      worker: impl
      start:
        to: code
      stages:
        code:
          prompt: Write the code.
          to: test
        test:
          prompt: Test the code.
          to: end
      to: end
`))
	f.finish("")
	f.expect(StateRunning, "code")
	f.finish("")
	f.expect(StateRunning, "test")
	f.finish("")
	if wi := f.expect(StateDone, "build"); len(wi.CurrentScope) != 0 {
		t.Fatalf("scope = %v", wi.CurrentScope)
	}
}

const gatedImplement = `    implement:
      worker: impl
      prompt: Implement the specification.
      gates:
        review_gate:
          prompt: Approve the implementation?
      to: end
`

// B5: a rejection must not fall through the single outgoing edge. Without
// onChangesRequested the stage runs again with the reason, twice, then a human
// is asked.
func TestRejectedGateReworksTheStageThenAsksAHuman(t *testing.T) {
	f := newFlow(t, flowFiles("    spec:\n      prompt: Write the specification.\n      to: implement\n"+gatedImplement))
	f.finish("")
	for i := 0; i < 2; i++ {
		f.finish("")
		f.decide(capability.ApprovalDenied, "tests are missing")
		f.expect(StateRunning, "implement")
		if !strings.Contains(f.lastPrompt(), "tests are missing") {
			t.Fatalf("rework prompt lacks the reason:\n%s", f.lastPrompt())
		}
	}
	f.finish("")
	f.decide(capability.ApprovalDenied, "still missing")
	f.expect(StateAwaitingHuman, "implement")
}

// Later stages and the foreman must see earlier results and human answers.
func TestEarlierResultsAndAnswersReachLaterPrompts(t *testing.T) {
	f := newFlow(t, wifConditionalFiles())
	f.finish("```aegis-output\n{\"summary\":\"SPEC-RESULT\",\"outputs\":{\"plan\":\"PLAN-42\"}}\n```")
	if !strings.Contains(f.lastPrompt(), "SPEC-RESULT") {
		t.Fatalf("foreman prompt lacks the stage result:\n%s", f.lastPrompt())
	}
	f.finish(wifDecision(`{"action":"ask_human","question":"Which branch?"}`))
	if _, _, err := f.svc.Followup(context.Background(), f.wi.ID, "USE-MAIN", "", 0, "human", "usr_alice"); err != nil {
		t.Fatalf("followup: %v", err)
	}
	for _, want := range []string{"USE-MAIN", "PLAN-42", "to=spec", "to=implement", "to=review"} {
		if !strings.Contains(f.lastPrompt(), want) {
			t.Fatalf("follow-up prompt lacks %q:\n%s", want, f.lastPrompt())
		}
	}
	f.finish(advanceTo("implement", "1"))
	f.expect(StateRunning, "implement")
	if !strings.Contains(f.lastPrompt(), "SPEC-RESULT") {
		t.Fatalf("stage prompt lacks the earlier result:\n%s", f.lastPrompt())
	}
}

// B6: a work item's own earlier run must not lock its branch.
func TestWorkItemKeepsItsBranchAcrossStages(t *testing.T) {
	h := wifNewHarness(t, wifBlueprintFiles())
	ctx := context.Background()
	create := func(key string) *flow {
		wi, _, err := h.svc.Create(ctx, CreateInput{
			FactoryID: wifFactoryID, Title: "Branch work", Body: "x", IdempotencyKey: key, BudgetUSD: 5,
			Source: "github", VerifiedDelivery: true,
			SourceRef: map[string]any{"repo": "acme/demo-app", "branch": "feature/x", "delivery_id": key},
			CreatedBy: "usr_alice", ActorType: "human",
		})
		if err != nil {
			t.Fatalf("create: %v", err)
		}
		other := *h
		other.wi = wi
		if err := h.svc.Advance(ctx, wi.ID); err != nil {
			t.Fatalf("advance: %v", err)
		}
		return &flow{&other, t}
	}
	first := create("b1")
	second := create("b2")
	second.expect(StateBlocked, "spec")
	first.finish("")
	first.expect(StateRunning, "implement")
}

// A gate declared on a group holds the work item after the group's last stage,
// and a rejection runs the group again.
func TestGateOnAGroupIsOpened(t *testing.T) {
	f := newFlow(t, flowFiles(`    spec:
      worker: foreman
      prompt: Write the specification.
      to: build
    build:
      worker: impl
      start:
        to: code
      stages:
        code:
          prompt: Write the code.
          to: end
      gates:
        release_gate:
          prompt: Approve the whole build?
      to: ship
    ship:
      worker: impl
      prompt: Ship it.
      to: end
`))
	f.finish("")
	f.expect(StateRunning, "code")
	f.finish("")
	f.expect(StateAwaitingGate, "build")
	f.decide(capability.ApprovalDenied, "no changelog")
	f.expect(StateRunning, "code")
	if !strings.Contains(f.lastPrompt(), "no changelog") {
		t.Fatalf("rework prompt lacks the reason:\n%s", f.lastPrompt())
	}
	f.finish("")
	f.expect(StateAwaitingGate, "build")
	f.decide(capability.ApprovalApproved, "")
	f.expect(StateRunning, "ship")
}
