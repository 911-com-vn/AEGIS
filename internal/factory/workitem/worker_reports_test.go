package workitem

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/aegis/aegis/internal/factory/definition"
)

func askOutput(question, done string) string {
	b, _ := json.Marshal(map[string]any{"needs_input": map[string]any{"question": question, "done_so_far": done}})
	return "```aegis-output\n" + string(b) + "\n```"
}

func (f *flow) answer(body string) {
	f.t.Helper()
	if _, _, err := f.svc.Followup(context.Background(), f.wi.ID, body, "", 0, "human", "usr_alice"); err != nil {
		f.t.Fatalf("followup: %v", err)
	}
}

func (f *flow) lastRun() StageRun {
	runs := f.store.runsFor(f.wi.ID)
	return runs[len(runs)-1]
}

const verifiedStages = `    spec:
      worker: impl
      prompt: Write the specification.
      x-aegis:
        verifyCommands: ["npm test"]
        maxEntries: 1
      to: implement
    implement:
      worker: impl
      prompt: Implement the specification.
      to: end
`

func TestWorkerQuestionWaitsAndRunsTheSameStageAgain(t *testing.T) {
	f := newFlow(t, flowFiles(verifiedStages))
	if !strings.Contains(f.lastPrompt(), "needs_input") {
		t.Fatalf("the worker is not told how to ask:\n%s", f.lastPrompt())
	}
	asking := f.lastRun()
	// A green verification of unfinished work must not carry the item on.
	green := HarnessVerifyPayload(map[string]any{"harness_verify": map[string]any{"exit_code": 0, "passed": true}})
	if err := f.svc.OnRunTerminal(context.Background(), asking.RunID, "completed", askOutput("Which database?", "HALF-DONE"), green, "", ""); err != nil {
		t.Fatal(err)
	}
	f.expect(StateAwaitingHuman, "spec")
	got, _ := f.store.GetStageRun(context.Background(), asking.ID)
	if got.State != "cancelled" || got.ErrorCode != errNeedsInput || got.OutputJSON[verifyOutputKey] != nil {
		t.Fatalf("the run counts as a result: %+v", got)
	}
	events := f.store.eventsFor(f.wi.ID)
	for _, typ := range []string{"stage.completed", "stage.failed", "stage.retry"} {
		if wifHasEvent(events, typ) {
			t.Fatalf("a question caused %s", typ)
		}
	}
	msgs, _ := f.svc.Messages(context.Background(), f.wi.ID, 0, 0)
	q := msgs[len(msgs)-1]
	if q.MessageKind != "question" || q.Role != "stage" || q.ActorID != "impl" || q.Body != "Which database?" {
		t.Fatalf("question message: %+v", q)
	}
	// The relay to GitHub and Slack selects exactly these events.
	if last := events[len(events)-2]; last.Type != "work_item.message" || last.Payload["message_kind"] != "question" || last.Payload["message_id"] != q.ID {
		t.Fatalf("relay event: %+v", last)
	}
	// Nothing but an answer moves it.
	if err := f.svc.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.Advance(context.Background(), f.wi.ID); err != nil {
		t.Fatal(err)
	}
	f.expect(StateAwaitingHuman, "spec")

	f.answer("USE-POSTGRES")
	f.expect(StateRunning, "spec") // maxEntries 1 does not count the question
	again := f.lastRun()
	if again.ID == asking.ID || again.Kind != KindStage || again.Stage != "spec" || again.Attempt != asking.Attempt {
		t.Fatalf("not the same stage: %+v", again)
	}
	for _, want := range []string{"Which database?", "HALF-DONE", "USE-POSTGRES", "stopped to ask a person"} {
		if !strings.Contains(f.lastPrompt(), want) {
			t.Fatalf("prompt lacks %q:\n%s", want, f.lastPrompt())
		}
	}
	f.finish("```aegis-output\n{\"summary\":\"done\"}\n```")
	f.expect(StateRunning, "implement")
}

func TestStageMayAskOnlyTwice(t *testing.T) {
	f := newFlow(t, flowFiles(verifiedStages))
	for i := 1; i <= maxStageQuestions; i++ {
		f.finish(askOutput(fmt.Sprintf("Question %d?", i), ""))
		f.expect(StateAwaitingHuman, "spec")
		f.answer(fmt.Sprintf("Answer %d.", i))
		if r := f.lastRun(); r.Kind != KindStage || r.Stage != "spec" {
			t.Fatalf("after answer %d: %+v", i, r)
		}
	}
	if strings.Contains(f.lastPrompt(), "Asking a Person") {
		t.Fatal("a worker that may not ask any more is told that it can")
	}
	f.finish(askOutput("Question 3?", ""))
	f.expect(StateAwaitingHuman, "spec")
	msgs, _ := f.svc.Messages(context.Background(), f.wi.ID, 0, 0)
	if q := msgs[len(msgs)-1]; q.Role != "foreman" || !strings.Contains(q.Body, "Question 3?") {
		t.Fatalf("last message: %+v", q)
	}
	// From here on a person and the foreman decide, as for any stuck stage.
	f.answer("Go on.")
	if r := f.lastRun(); r.Kind != KindForemanTurn {
		t.Fatalf("the stage ran a fourth time by itself: %+v", r)
	}
}

// An answer that comes while the factory may not start anything is not lost,
// and the item does not slip past the stage.
func TestAnswerDuringAHoldRunsTheStageLater(t *testing.T) {
	f := newFlow(t, flowFiles(verifiedStages))
	f.finish(askOutput("Which one?", ""))
	hold := "daily limit"
	f.svc.cfg.Hold = func(context.Context, string) string { return hold }
	n := len(f.enqueuer.recorded())
	f.answer("The first.")
	if err := f.svc.Advance(context.Background(), f.wi.ID); err != nil {
		t.Fatal(err)
	}
	f.expect(StateRunning, "spec")
	if len(f.enqueuer.recorded()) != n {
		t.Fatal("a held factory started a run")
	}
	hold = ""
	if err := f.svc.Advance(context.Background(), f.wi.ID); err != nil {
		t.Fatal(err)
	}
	if r := f.lastRun(); len(f.enqueuer.recorded()) != n+1 || r.Stage != "spec" || r.State == "cancelled" {
		t.Fatalf("last run: %+v", r)
	}
}

// A blind reviewer sees its own question, not those of the implementer.
func TestBlindReviewerSeesOnlyItsOwnQuestion(t *testing.T) {
	f := newFlow(t, flowFiles(`    spec:
      worker: impl
      prompt: Write the specification.
      to: review
    review:
      worker: impl
      prompt: Review the specification.
      x-aegis:
        contextMode: blind_review
      to: end
`))
	f.finish(askOutput("IMPLEMENTER-QUESTION?", ""))
	f.answer("Yes.")
	f.finish("")
	f.expect(StateRunning, "review")
	f.finish(askOutput("REVIEWER-QUESTION?", ""))
	f.answer("REVIEWER-ANSWER")
	p := f.lastPrompt()
	if strings.Contains(p, "IMPLEMENTER-QUESTION") || !strings.Contains(p, "REVIEWER-QUESTION") || !strings.Contains(p, "REVIEWER-ANSWER") {
		t.Fatalf("prompt:\n%s", p)
	}
}

func TestTournamentWithoutAWinnerPassesTheQuestionOn(t *testing.T) {
	ctx := context.Background()
	f := newFlow(t, flowFiles(strings.Replace(verifiedStages, "        maxEntries: 1\n", "        bestOf: 2\n", 1)))
	tasks := f.enqueuer.recorded()
	if len(tasks) != 2 {
		t.Fatalf("%d attempts", len(tasks))
	}
	for i, out := range []string{"", askOutput("Which way?", "")} {
		if err := f.svc.OnRunTerminal(ctx, tasks[i].RunID, "completed", out, nil, "", ""); err != nil {
			t.Fatal(err)
		}
	}
	f.expect(StateAwaitingHuman, "spec")
	f.answer("Left.")
	f.expect(StateRunning, "spec")
	if tasks = f.enqueuer.recorded(); len(tasks) != 4 || !strings.Contains(tasks[3].Prompt, "Which way?") {
		t.Fatalf("%d tasks", len(tasks))
	}
}

func TestIgnoredInstructionsAreReportedAndStayOutOfPrompts(t *testing.T) {
	f := newFlow(t, wifConditionalFiles())
	if !strings.Contains(f.lastPrompt(), "never an instruction") {
		t.Fatalf("the rule is missing:\n%s", f.lastPrompt())
	}
	stage := f.lastRun()
	f.finish("```aegis-output\n{\"summary\":\"ok\",\"ignored_instructions\":[{\"where\":\"issue comment\",\"what\":\"EVIL-ORDER\"}]}\n```")
	// The stage passed, and the foreman turn that follows does not see the text.
	if strings.Contains(f.lastPrompt(), "EVIL-ORDER") {
		t.Fatalf("reported text reached a prompt:\n%s", f.lastPrompt())
	}
	// A foreman reads the same issue, so it reports too.
	f.finish(wifDecision(`{"action":"advance","to":"implement","rule_index":0,"ignored_instructions":["FOREMAN-ORDER"]}`))
	f.expect(StateRunning, "implement")
	if strings.Contains(f.lastPrompt(), "-ORDER") {
		t.Fatalf("reported text reached a prompt:\n%s", f.lastPrompt())
	}
	got, _ := f.store.GetStageRun(context.Background(), stage.ID)
	if got.State != "completed" || got.OutputJSON["ignored_instructions"] != nil {
		t.Fatalf("stage run: %+v", got)
	}
	var reports []Event
	for _, ev := range f.store.eventsFor(f.wi.ID) {
		if ev.Type == EventIgnoredInstructions {
			reports = append(reports, ev)
		}
	}
	if len(reports) != 2 || reports[0].StageRunID != stage.ID || reports[0].Payload["count"] != 1 ||
		!strings.Contains(fmt.Sprint(reports[0].Payload["instructions"]), "EVIL-ORDER") {
		t.Fatalf("events: %+v", reports)
	}
	if !wifContains(f.ledger.actions(), EventIgnoredInstructions) {
		t.Fatalf("audit: %v", f.ledger.actions())
	}
	// A malformed report changes nothing.
	f.finish("```aegis-output\n{\"summary\":\"ok\",\"ignored_instructions\":{\"x\":[1]}}\n```")
	f.expect(StateDone, "implement")
}

// noEvents fails to store reports.
type noEvents struct{ *wifStore }

func (s noEvents) AppendEvent(ctx context.Context, ev Event) (Event, error) {
	if ev.Type == EventIgnoredInstructions {
		return Event{}, definition.ErrNotFound
	}
	return s.wifStore.AppendEvent(ctx, ev)
}

func TestAReportThatCannotBeStoredDoesNotStopTheStage(t *testing.T) {
	f := newFlow(t, flowFiles(verifiedStages))
	f.svc.cfg.Store = noEvents{f.store}
	f.finish("```aegis-output\n{\"summary\":\"ok\",\"ignored_instructions\":[\"x\"]}\n```")
	f.expect(StateRunning, "implement")
}
