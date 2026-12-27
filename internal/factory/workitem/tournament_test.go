package workitem

import (
	"context"
	"strings"
	"testing"
)

func TestSelectTournamentWinnerMechanicalOrdering(t *testing.T) {
	children := []StageRun{
		{
			ID: "stgr_1", Branch: "attempt-1", State: "completed",
			OutputJSON: map[string]any{
				"_verify": map[string]any{"passed": false, "exit_code": 1, "diff_added": 2, "runtime_ms": 50},
			},
		},
		{
			ID: "stgr_2", Branch: "attempt-2", State: "completed",
			OutputJSON: map[string]any{
				"_verify": map[string]any{"passed": true, "exit_code": 0, "diff_added": 120, "runtime_ms": 200},
			},
		},
		{
			ID: "stgr_3", Branch: "attempt-3", State: "completed",
			OutputJSON: map[string]any{
				"_verify": map[string]any{"passed": true, "exit_code": 0, "diff_added": 45, "runtime_ms": 900},
			},
		},
	}
	win, ranking := SelectTournamentWinner(children)
	if win == nil || win.Branch != "attempt-3" {
		t.Fatalf("expected attempt-3 (smallest passing diff_added), got %+v (ranking=%+v)", win, ranking)
	}

	// Tie on diff_added -> faster runtime_ms wins.
	tieChildren := []StageRun{
		{
			ID: "stgr_a", Branch: "attempt-1", State: "completed",
			OutputJSON: map[string]any{
				"_verify": map[string]any{"passed": true, "exit_code": 0, "diff_added": 50, "runtime_ms": 800},
			},
		},
		{
			ID: "stgr_b", Branch: "attempt-2", State: "completed",
			OutputJSON: map[string]any{
				"_verify": map[string]any{"passed": true, "exit_code": 0, "diff_added": 50, "runtime_ms": 300},
			},
		},
	}
	win2, _ := SelectTournamentWinner(tieChildren)
	if win2 == nil || win2.Branch != "attempt-2" {
		t.Fatalf("expected attempt-2 (faster runtime tie-breaker), got %+v", win2)
	}
}

func TestBestOf3TournamentEndToEndAdvancesOnlyWinnerToBlindReview(t *testing.T) {
	ctx := context.Background()
	h := wifNewHarness(t, map[string]string{
		"factory.yaml": `schemaVersion: "0.2.0"
name: bestof3-demo
repositories:
  - owner: acme
    name: app
workerDefaults:
  x-aegis:
    engine: mock
x-aegis:
  budget:
    maxUsdPerTask: 10.0
blueprint:
  worker: foreman
  start:
    to: implement
  stages:
    implement:
      worker: implement
      prompt: Solve the hard performance problem.
      x-aegis:
        bestOf: 3
        verifyCommands: ["npm test"]
        maxAddedLines: 500
      to:
        - stage: review
          when: Harness verify passed.
          x-aegis: {if: {output: "verify.passed", equals: true}}
        - stage: implement
          when: Harness verify failed.
          x-aegis: {if: {output: "verify.passed", equals: false}}
    review:
      worker: review
      prompt: Review the winning diff.
      x-aegis:
        contextMode: blind_review
      to: end
`,
		"workers/foreman/worker.md":   "---\nworkerRole: foreman\n---\nCoordinate.",
		"workers/implement/worker.md": "---\nworkerRole: implement\n---\nImplement.",
		"workers/review/worker.md":    "---\nworkerRole: review\nx-aegis:\n  profile: readonly\n  reasoningLevel: low\n---\nReview.",
	})

	if err := h.svc.Advance(ctx, h.wi.ID); err != nil {
		t.Fatalf("Advance: %v", err)
	}
	tasks := h.enqueuer.recorded()
	if len(tasks) != 3 {
		t.Fatalf("expected 3 tournament attempt tasks, got %d", len(tasks))
	}
	// Verify isolated branch slots and divergent prompts on attempts 2 & 3.
	for i, task := range tasks {
		wantSlot := "attempt-" + string(rune('1'+i))
		if task.Context["branch_slot"] != wantSlot {
			t.Fatalf("task %d expected branch_slot=%s, got %+v", i, wantSlot, task.Context["branch_slot"])
		}
		ws, _ := task.Context["workspace"].(map[string]any)
		if ws["branch_slot"] != wantSlot {
			t.Fatalf("task %d expected workspace.branch_slot=%s, got %+v", i, wantSlot, ws)
		}
		if i >= 1 && !strings.Contains(task.Prompt, "genuinely different approach") {
			t.Fatalf("attempt %d missing divergent prompt guidance:\n%s", i+1, task.Prompt)
		}
	}

	// Attempt 1 fails verify (even with tiny diff).
	if err := h.svc.OnRunTerminal(ctx, tasks[0].RunID, "completed",
		"```aegis-output\n{\"summary\":\"attempt 1\"}\n```",
		HarnessVerifyPayload(map[string]any{"harness_verify": map[string]any{
			"exit_code": 1, "runtime_ms": 100, "diff_added": 5, "diff_deleted": 0, "diff_ok": true, "forbidden_ok": true, "passed": false,
		}}), "", ""); err != nil {
		t.Fatalf("attempt 1 terminal: %v", err)
	}
	// Must NOT advance yet (2 children still running).
	if len(h.enqueuer.recorded()) != 3 {
		t.Fatalf("expected tournament to wait for remaining attempts")
	}

	// Attempt 2 passes with 120 added lines.
	if err := h.svc.OnRunTerminal(ctx, tasks[1].RunID, "completed",
		"```aegis-output\n{\"summary\":\"attempt 2\"}\n```",
		HarnessVerifyPayload(map[string]any{"harness_verify": map[string]any{
			"exit_code": 0, "runtime_ms": 200, "diff_added": 120, "diff_deleted": 10, "diff_ok": true, "forbidden_ok": true, "passed": true,
		}}), "", ""); err != nil {
		t.Fatalf("attempt 2 terminal: %v", err)
	}
	if len(h.enqueuer.recorded()) != 3 {
		t.Fatalf("expected tournament to wait for attempt 3")
	}

	// Attempt 3 passes with 35 added lines -> mechanical winner!
	if err := h.svc.OnRunTerminal(ctx, tasks[2].RunID, "completed",
		"```aegis-output\n{\"summary\":\"attempt 3 concise fix\"}\n```",
		HarnessVerifyPayload(map[string]any{"harness_verify": map[string]any{
			"exit_code": 0, "runtime_ms": 500, "diff_added": 35, "diff_deleted": 20, "diff_ok": true, "forbidden_ok": true, "passed": true,
		}}), "", ""); err != nil {
		t.Fatalf("attempt 3 terminal: %v", err)
	}

	// Exactly ONE blind_review task must now be dispatched (not 3).
	tasks = h.enqueuer.recorded()
	if len(tasks) != 4 || tasks[3].Context["stage"] != "review" {
		t.Fatalf("expected 1 review task after tournament completion, got %d tasks", len(tasks))
	}
	wi, err := h.store.Get(ctx, h.wi.ID)
	if err != nil {
		t.Fatal(err)
	}
	if wi.Result["winner_branch_slot"] != "attempt-3" {
		t.Fatalf("expected winner_branch_slot=attempt-3, got %+v", wi.Result)
	}
	foundEvidence := false
	for _, ev := range h.store.evidenceList() {
		if ev.Kind == EvidenceTournamentSelect && ev.Method == MethodDeterministic && ev.Chosen["winner_branch"] == "attempt-3" {
			foundEvidence = true
		}
	}
	if !foundEvidence {
		t.Fatalf("expected deterministic tournament_select evidence for attempt-3")
	}
}
