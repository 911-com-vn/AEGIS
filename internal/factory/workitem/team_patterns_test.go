package workitem

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/aegis/aegis/internal/factory/templates"
)

// finishNewest ends the newest run with the given summary and outputs.
func finishNewest(t *testing.T, h *wifHarness, summary, outputs string) {
	t.Helper()
	tasks := h.enqueuer.recorded()
	text := fmt.Sprintf("```aegis-output\n{\"summary\":%q,\"outputs\":%s}\n```", summary, outputs)
	if err := h.svc.OnRunTerminal(context.Background(), tasks[len(tasks)-1].RunID, "completed", text, nil, "", ""); err != nil {
		t.Fatal(err)
	}
}

func TestPlanAndWorkTemplateLoopsUntilNoTaskIsLeft(t *testing.T) {
	rendered, err := templates.Render("plan-and-work", "acme/app")
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{}
	for _, f := range rendered {
		files[f.Path] = string(f.Content)
	}
	h := wifNewHarness(t, files)
	if err := h.svc.Advance(context.Background(), h.wi.ID); err != nil {
		t.Fatal(err)
	}
	for i, step := range []struct{ stage, summary, outputs, sees string }{
		{"plan", "two tasks", `{"tasks":[{"id":"t1"},{"id":"t2"}]}`, ""},
		{"work", "first done", `{"task_id":"t1","all_done":false}`, `"id":"t2"`},
		{"work", "second done", `{"task_id":"t2","all_done":true}`, "first done"},
		{"review", "a test is missing", `{"approved":false}`, ""},
		{"work", "test added", `{"all_done":true}`, "a test is missing"},
		{"review", "fine", `{"approved":true}`, ""},
	} {
		tasks := h.enqueuer.recorded()
		last := tasks[len(tasks)-1]
		if len(tasks) != i+1 || last.Context["stage"] != step.stage {
			t.Fatalf("step %d: %d runs, newest is %v, want %s", i, len(tasks), last.Context["stage"], step.stage)
		}
		if !strings.Contains(last.Prompt, step.sees) {
			t.Fatalf("step %d: %s was not told %q:\n%s", i, step.stage, step.sees, last.Prompt)
		}
		finishNewest(t, h, step.summary, step.outputs)
	}
	wi, err := h.store.Get(context.Background(), h.wi.ID)
	if err != nil || wi.State != StateDone || len(h.enqueuer.recorded()) != 6 {
		t.Fatalf("state %s after %d runs: %v", wi.State, len(h.enqueuer.recorded()), err)
	}
}

// docs/runbooks/factory-blueprints.md builds "broadcast" on this.
func TestStageAfterBestOfReadsEveryAttempt(t *testing.T) {
	h := wifNewHarness(t, map[string]string{
		"factory.yaml": `schemaVersion: "0.2.0"
name: broadcast
repositories: []
workerDefaults:
  x-aegis:
    engine: mock
blueprint:
  worker: foreman
  start:
    to: opinions
  stages:
    opinions:
      worker: foreman
      prompt: Propose a design.
      x-aegis:
        bestOf: 2
        forbiddenPaths: ["**"]
      to: conclude
    conclude:
      worker: foreman
      prompt: Compare the proposals.
      to: end
`,
		"workers/foreman/worker.md": "---\nworkerRole: foreman\n---\nCoordinate.",
	})
	ctx := context.Background()
	if err := h.svc.Advance(ctx, h.wi.ID); err != nil {
		t.Fatal(err)
	}
	attempts := h.enqueuer.recorded()
	if len(attempts) != 2 {
		t.Fatalf("%d attempts", len(attempts))
	}
	for i, task := range attempts {
		if err := h.svc.OnRunTerminal(ctx, task.RunID, "completed",
			fmt.Sprintf("```aegis-output\n{\"summary\":\"idea %d\"}\n```", i+1),
			HarnessVerifyPayload(map[string]any{"harness_verify": map[string]any{"exit_code": 0, "passed": true}}), "", ""); err != nil {
			t.Fatal(err)
		}
	}
	tasks := h.enqueuer.recorded()
	last := tasks[len(tasks)-1]
	if len(tasks) != 3 || last.Context["stage"] != "conclude" || !strings.Contains(last.Prompt, "idea 1") || !strings.Contains(last.Prompt, "idea 2") {
		t.Fatalf("%d runs; the next stage must read both ideas:\n%s", len(tasks), last.Prompt)
	}
}
