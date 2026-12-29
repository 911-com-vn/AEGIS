package workitem

import (
	"context"
	"strings"
	"testing"

	"github.com/aegis/aegis/internal/capability"
)

func (f *flow) pause(on bool) {
	fac := f.store.factories[wifFactoryID]
	fac.Paused = on
	f.store.addFactory(fac)
}

// awaitPR brings the item to where its pull request waits for a person.
func (f *flow) awaitPR() {
	f.t.Helper()
	ctx := context.Background()
	if err := f.svc.withWorkItemTx(ctx, func(ctx context.Context) error {
		wi, err := f.store.Lock(ctx, f.wi.ID)
		if err != nil {
			return err
		}
		return f.svc.svcTransition(ctx, &wi, "", StateAwaitingHuman, ReasonAwaitingMerge, wi.CurrentStage, "", "system", "system:publisher", nil)
	}); err != nil {
		f.t.Fatal(err)
	}
}

// What a person asks for while the factory is paused starts later, once, at the
// same stage and attempt, and with what they said.
func TestWorkAskedForDuringAPauseStartsLater(t *testing.T) {
	ctx := context.Background()
	gated := flowFiles("    spec:\n      prompt: Write the specification.\n      to: implement\n" + gatedImplement)
	revise := func(f *flow) {
		if ok, err := f.svc.Revise(ctx, f.wi.ID, "spec", "HUMAN-WORDS", "human", "usr_bob"); err != nil || !ok {
			f.t.Fatalf("revise: %v %v", ok, err)
		}
	}
	for name, tc := range map[string]struct {
		files   map[string]string
		before  func(*flow)
		ask     func(*flow)
		stage   string
		attempt int
	}{
		"review of a pull request": {gated, func(f *flow) { f.finish(""); f.finish(""); f.awaitPR() }, revise, "spec", 1},
		"rejected gate": {gated, func(f *flow) { f.finish(""); f.finish("") },
			func(f *flow) { f.decide(capability.ApprovalDenied, "HUMAN-WORDS") }, "implement", 2},
		"approved gate": {flowFiles("    spec:\n      prompt: Write.\n      gates:\n        ok:\n          prompt: Fine?\n      to: implement\n    implement:\n      worker: impl\n      prompt: Do it.\n      to: end\n"),
			func(f *flow) { f.finish("") }, func(f *flow) { f.decide(capability.ApprovalApproved, "") }, "implement", 1},
		"rejected gate of a group": {flowFiles("    spec:\n      prompt: Write.\n      to: build\n    build:\n      worker: impl\n      start:\n        to: code\n      stages:\n        code:\n          prompt: Write the code.\n          to: end\n      gates:\n        ok:\n          prompt: Fine?\n      to: end\n"),
			func(f *flow) { f.finish(""); f.finish("") }, func(f *flow) { f.decide(capability.ApprovalDenied, "HUMAN-WORDS") }, "code", 1},
		"answer that the foreman acts on": {wifConditionalFiles(), func(f *flow) {
			f.finish("")
			f.finish(wifDecision(`{"action":"ask_human","question":"Which branch?"}`))
			if _, _, err := f.svc.Followup(ctx, f.wi.ID, "HUMAN-WORDS", "", 0, "human", "usr_alice"); err != nil {
				f.t.Fatal(err)
			}
		}, func(f *flow) { f.finish(advanceTo("implement", "1")) }, "implement", 1},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFlow(t, tc.files)
			tc.before(f)
			n := len(f.enqueuer.recorded())
			f.pause(true)
			tc.ask(f)
			for range 3 {
				if err := f.svc.Advance(ctx, f.wi.ID); err != nil {
					t.Fatal(err)
				}
			}
			if got := len(f.enqueuer.recorded()); got != n {
				t.Fatalf("a paused factory started %d runs", got-n)
			}
			if wi, _ := f.svc.Get(ctx, f.wi.ID); wi.State != StateRunning {
				t.Fatalf("state %s while it waits", wi.State)
			}
			f.pause(false)
			for range 2 {
				if err := f.svc.Advance(ctx, f.wi.ID); err != nil {
					t.Fatal(err)
				}
			}
			f.expect(StateRunning, tc.stage)
			runs := f.store.runsFor(f.wi.ID)
			last := runs[len(runs)-1]
			if got := len(f.enqueuer.recorded()); got != n+1 || last.Stage != tc.stage || last.Attempt != tc.attempt {
				t.Fatalf("%d new runs, the last: %+v", got-n, last)
			}
			if name != "approved gate" && !strings.Contains(f.lastPrompt(), "HUMAN-WORDS") {
				t.Fatalf("the run does not know what was asked:\n%s", f.lastPrompt())
			}
		})
	}
}
