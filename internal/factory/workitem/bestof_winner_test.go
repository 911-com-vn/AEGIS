package workitem

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/aegis/aegis/internal/factory/definition"
)

const bestOfFactory = `schemaVersion: "0.2.0"
name: bestof
repositories:
  - owner: acme
    name: app
workerDefaults:
  x-aegis:
    engine: claude
x-aegis:
  publish:
    mode: draft_pr
blueprint:
  worker: foreman
  start:
    to: implement
  stages:
    implement:
      worker: foreman
      prompt: Fix it.
      x-aegis:
        bestOf: 3
        maxAddedLines: 500
      to: review
    review:
      worker: foreman
      prompt: Review it.
      to: end
`

// bestOfHarness is a factory that publishes, with a clock that moves.
func bestOfHarness(t *testing.T, factoryYAML string) (*wifHarness, *[]Publication) {
	t.Helper()
	h := wifNewHarness(t, map[string]string{
		"factory.yaml":              factoryYAML,
		"workers/foreman/worker.md": "---\nworkerRole: foreman\n---\nCoordinate.",
	})
	now := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	h.svc.cfg.Now = func() time.Time { now = now.Add(time.Second); return now }
	published := &[]Publication{}
	h.svc.cfg.Publish = func(_ context.Context, p Publication) error { *published = append(*published, p); return nil }
	if err := h.svc.Advance(context.Background(), h.wi.ID); err != nil {
		t.Fatal(err)
	}
	return h, published
}

func fullSHA(n int) string { return strings.Repeat(fmt.Sprint(n), 40) }

// finishAttempts ends the three newest runs; added < 0 means the checks failed.
// Attempt i reports commit fullSHA(base+i).
func finishAttempts(t *testing.T, h *wifHarness, base int, added ...int) {
	t.Helper()
	tasks := h.enqueuer.recorded()
	if len(tasks) < len(added) {
		t.Fatalf("%d runs, want at least %d", len(tasks), len(added))
	}
	for i, task := range tasks[len(tasks)-len(added):] {
		if want := fmt.Sprintf("attempt-%d", i+1); task.Context["branch_slot"] != want {
			t.Fatalf("run %d is %v, want %s", i, task.Context["branch_slot"], want)
		}
		sha := fullSHA(base + i + 1)
		if err := h.svc.OnRunTerminal(context.Background(), task.RunID, "completed",
			fmt.Sprintf("```aegis-output\n{\"summary\":\"try %d\"}\n```", base+i+1),
			HarnessVerifyPayload(map[string]any{"harness_verify": map[string]any{
				"exit_code": 0, "passed": added[i] >= 0, "diff_added": added[i], "files_changed": 1,
				"base_sha": fullSHA(0), "commit_sha": sha, "tree_sha": sha,
			}}), "", ""); err != nil {
			t.Fatal(err)
		}
	}
}

func newestWorkspace(t *testing.T, h *wifHarness) map[string]any {
	t.Helper()
	tasks := h.enqueuer.recorded()
	ws, _ := tasks[len(tasks)-1].Context["workspace"].(map[string]any)
	if ws == nil {
		t.Fatal("no workspace")
	}
	return ws
}

func TestPublicationTakesTheWinnersChange(t *testing.T) {
	h, published := bestOfHarness(t, bestOfFactory)
	attempts := h.enqueuer.recorded()
	finishAttempts(t, h, 0, 50, 10, 90) // attempt-2 wins; attempt-3 is the newest
	finishNewest(t, h, "looks good", "{}")
	if len(*published) != 1 {
		t.Fatalf("%d publications", len(*published))
	}
	p := (*published)[0]
	if p.CommitSHA != fullSHA(2) || p.Summary != "try 2" || p.RunID != attempts[1].RunID {
		t.Fatalf("published %s (%q) of run %s, want the change of attempt-2, run %s", p.CommitSHA, p.Summary, p.RunID, attempts[1].RunID)
	}
	if p.Stage != "implement" || p.ReviewSummary != "looks good" || p.ReviewRounds != 1 {
		t.Fatalf("stage %q, review %q, %d rounds", p.Stage, p.ReviewSummary, p.ReviewRounds)
	}
}

func TestStagesAfterBestOfStartFromTheWinner(t *testing.T) {
	h, _ := bestOfHarness(t, bestOfFactory)
	first := h.enqueuer.recorded()
	if ws := newestWorkspace(t, h); ws["promote"] != nil {
		t.Fatalf("nothing was chosen yet: %v", ws)
	}
	finishAttempts(t, h, 0, 50, 10, 90)
	want := map[string]any{"slot": "attempt-2", "id": svcStageRunIDForRun(first[1].RunID)}
	if got := newestWorkspace(t, h)["promote"]; fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("review promotes %v, want %v", got, want)
	}
	prompt := h.enqueuer.recorded()[3].Prompt
	if strings.Count(prompt, `"files_kept":true`) != 1 || !strings.Contains(prompt, `"branch":"attempt-2","files_kept":true`) || strings.Count(prompt, "try 2") != 1 {
		t.Fatalf("the reviewer must know whose files it sees:\n%s", prompt)
	}

	// A revision starts three new attempts, each from the winner's files.
	finishNewest(t, h, "looks good", "{}")
	if ok, err := h.svc.Revise(context.Background(), h.wi.ID, "implement", "CI failed", "system", "system:publisher"); err != nil || !ok {
		t.Fatalf("revise: %v %v", ok, err)
	}
	ws := newestWorkspace(t, h)
	old, _ := first[2].Context["workspace"].(map[string]any)
	if fmt.Sprint(ws["promote"]) != fmt.Sprint(want) || ws["slot_start"] == old["slot_start"] || ws["branch_slot"] != "attempt-3" {
		t.Fatalf("revision got %v, the first round %v", ws, old)
	}
	tasks := h.enqueuer.recorded()
	keys := map[string]bool{}
	for _, task := range append(first[:3:3], tasks[len(tasks)-3:]...) {
		sr, err := h.store.GetStageRun(context.Background(), svcStageRunIDForRun(task.RunID))
		if err != nil {
			t.Fatal(err)
		}
		keys[sr.SessionKey] = true
	}
	if len(keys) != 6 {
		t.Fatalf("an agent whose files were replaced must not continue its old session: %v", keys)
	}
}

func TestBestOfRoundWithoutWinnerContinuesInItsSlots(t *testing.T) {
	h, _ := bestOfHarness(t, strings.Replace(bestOfFactory, "      to: review\n", `      to:
        - stage: review
          when: Passed.
          x-aegis: {if: {output: "verify.passed", equals: true}}
        - stage: implement
          when: Failed.
          x-aegis: {if: {output: "verify.passed", equals: false}}
`, 1))
	before := newestWorkspace(t, h)
	finishAttempts(t, h, 0, -1, -1, -1)
	after := newestWorkspace(t, h)
	if after["promote"] != nil || after["slot_start"] != before["slot_start"] || after["branch_slot"] != "attempt-3" {
		t.Fatalf("before %v, after %v", before, after)
	}
}

func TestGroupEndingInBestOfHasTheWinnersOutput(t *testing.T) {
	h, _ := bestOfHarness(t, `schemaVersion: "0.2.0"
name: bestof
repositories:
  - owner: acme
    name: app
workerDefaults:
  x-aegis:
    engine: claude
blueprint:
  worker: foreman
  start:
    to: build
  stages:
    build:
      worker: foreman
      gates:
        approve:
          prompt: OK?
          outputs: approved, changes_requested
      start:
        to: implement
      stages:
        implement:
          worker: foreman
          prompt: Fix it.
          x-aegis:
            bestOf: 3
            maxAddedLines: 500
          to: end
      to: end
`)
	finishAttempts(t, h, 0, 50, 10, 90)
	runs, err := h.store.ListStageRuns(context.Background(), h.wi.ID)
	if err != nil {
		t.Fatal(err)
	}
	last := runs[len(runs)-1]
	if last.Purpose != purposeGroupReview || last.OutputJSON["summary"] != "try 2" {
		t.Fatalf("the gate is decided on %q (%s)", last.OutputJSON["summary"], last.Purpose)
	}
}

type pgStoreWithSnapshot struct {
	*PostgresStore
	fake *wifStore
}

func (s pgStoreWithSnapshot) Snapshot(ctx context.Context, id string) (definition.Snapshot, error) {
	return s.fake.Snapshot(ctx, id)
}

// The schema has to accept what a bestOf stage records.
func TestBestOfFinishesInPostgres(t *testing.T) {
	dsn := os.Getenv("AEGIS_TEST_PG")
	if dsn == "" {
		dsn = os.Getenv("AEGIS_PG_DSN")
	}
	if dsn == "" {
		t.Skip("AEGIS_TEST_PG / AEGIS_PG_DSN not set")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()

	h, published := bestOfHarness(t, bestOfFactory)
	h.svc.cfg.Store = pgStoreWithSnapshot{NewPostgresStore(pool), h.store}
	wi, _, err := h.svc.Create(ctx, CreateInput{FactoryID: wifFactoryID, Title: "Ship it", Body: "Please.", BudgetUSD: 5, CreatedBy: "usr_alice"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _, _, _ = h.svc.Cancel(ctx, wi.ID, "test over", "usr_alice") })
	if err := h.svc.Advance(ctx, wi.ID); err != nil {
		t.Fatal(err)
	}
	finishAttempts(t, h, 0, 50, 10, 90)
	if promote, _ := newestWorkspace(t, h)["promote"].(map[string]any); promote["slot"] != "attempt-2" {
		t.Fatalf("promote %v", promote)
	}
	finishNewest(t, h, "looks good", "{}")
	if len(*published) != 1 || (*published)[0].CommitSHA != fullSHA(2) {
		t.Fatalf("published %+v", *published)
	}
}

// A gateway that stops between the commit and the queue loses attempts.
func TestAttemptsNeverSentDoNotHoldTheTournament(t *testing.T) {
	lose := func(h *wifHarness, runIDs ...string) {
		h.store.mu.Lock()
		defer h.store.mu.Unlock()
		for _, id := range runIDs {
			sr := h.store.runs[svcStageRunIDForRun(id)]
			sr.State, sr.CreatedAt = "queued", sr.CreatedAt.Add(-2*dispatchGrace)
			h.store.runs[sr.ID] = sr
		}
	}
	start := func(t *testing.T) (*wifHarness, []string, *[]string) {
		h, _ := bestOfHarness(t, bestOfFactory)
		cancelled := &[]string{}
		h.svc.cfg.CancelRun = func(_ context.Context, _, runID string) error { *cancelled = append(*cancelled, runID); return nil }
		var ids []string
		for _, task := range h.enqueuer.recorded() {
			ids = append(ids, task.RunID)
		}
		return h, ids, cancelled
	}
	verified := HarnessVerifyPayload(map[string]any{"harness_verify": map[string]any{"passed": true, "exit_code": 0}})
	ctx := context.Background()

	t.Run("one is lost, another wins", func(t *testing.T) {
		h, ids, cancelled := start(t)
		for _, id := range ids[:2] {
			if err := h.svc.OnRunTerminal(ctx, id, "completed", "```aegis-output\n{\"summary\":\"ok\"}\n```", verified, "", ""); err != nil {
				t.Fatal(err)
			}
		}
		lose(h, ids[2])
		if err := h.svc.Tick(ctx); err != nil {
			t.Fatal(err)
		}
		tasks := h.enqueuer.recorded()
		if len(tasks) != 4 || tasks[3].Context["stage"] != "review" || len(*cancelled) != 1 || (*cancelled)[0] != ids[2] {
			t.Fatalf("%d runs, cancelled %v", len(tasks), *cancelled)
		}
	})
	t.Run("all are lost, again and again", func(t *testing.T) {
		h, ids, _ := start(t)
		for round := 2; round <= 3; round++ {
			lose(h, ids...)
			if err := h.svc.Tick(ctx); err != nil {
				t.Fatal(err)
			}
			tasks := h.enqueuer.recorded()
			if len(tasks) != 3*round || tasks[len(tasks)-1].Context["stage"] != "implement" {
				t.Fatalf("round %d: %d runs; the stage has to start again", round, len(tasks))
			}
			ids = ids[:0]
			for _, task := range tasks[len(tasks)-3:] {
				ids = append(ids, task.RunID)
			}
		}
		lose(h, ids...)
		if err := h.svc.Tick(ctx); err != nil {
			t.Fatal(err)
		}
		if wi, _ := h.store.Get(ctx, h.wi.ID); wi.State != StateBlocked || len(h.enqueuer.recorded()) != 9 {
			t.Fatalf("state %s after %d runs", wi.State, len(h.enqueuer.recorded()))
		}
	})
}

func TestBestOfRoundIsOneEntry(t *testing.T) {
	h, _ := bestOfHarness(t, strings.Replace(strings.Replace(bestOfFactory, "        bestOf: 3\n", "        bestOf: 3\n        maxEntries: 2\n", 1), "      to: review\n", "      to: implement\n", 1))
	finishAttempts(t, h, 0, 1, 2, 3)
	if n := len(h.enqueuer.recorded()); n != 6 {
		t.Fatalf("%d runs, want a second round", n)
	}
	finishAttempts(t, h, 3, 1, 2, 3)
	wi, _ := h.store.Get(context.Background(), h.wi.ID)
	if n := len(h.enqueuer.recorded()); n != 6 || wi.State != StateBlocked {
		t.Fatalf("%d runs, state %s; two entries are allowed", n, wi.State)
	}
}

// The findings of a scan are read from the final run.
func TestFinalRunOfABestOfStageIsTheWinner(t *testing.T) {
	h, _ := bestOfHarness(t, strings.Replace(bestOfFactory, "      to: review\n", "      to: end\n", 1))
	attempts := h.enqueuer.recorded()
	finishAttempts(t, h, 0, 50, 10, 90)
	runs, err := h.store.ListStageRuns(context.Background(), h.wi.ID)
	if err != nil {
		t.Fatal(err)
	}
	if last := FinalRun(runs); last == nil || last.OutputJSON["summary"] != "try 2" || last.RunID != attempts[1].RunID {
		t.Fatalf("final run %+v", last)
	}
	if FinalRun(nil) != nil {
		t.Fatal("no runs, no final run")
	}
}

func TestAttemptThatTimesOutLoses(t *testing.T) {
	ctx := context.Background()
	for _, passes := range []bool{true, false} {
		h, _ := bestOfHarness(t, bestOfFactory)
		cancelled := []string{}
		h.svc.cfg.CancelRun = func(_ context.Context, _, runID string) error { cancelled = append(cancelled, runID); return nil }
		tasks := h.enqueuer.recorded()
		for _, task := range tasks[:2] {
			if err := h.svc.OnRunTerminal(ctx, task.RunID, "completed", "done",
				HarnessVerifyPayload(map[string]any{"harness_verify": map[string]any{"passed": passes, "exit_code": 0}}), "", ""); err != nil {
				t.Fatal(err)
			}
		}
		now := h.svc.cfg.Now().Add(h.svc.cfg.StageTimeout + time.Minute)
		h.svc.cfg.Now = func() time.Time { return now }
		if err := h.svc.Tick(ctx); err != nil {
			t.Fatal(err)
		}
		if len(cancelled) == 0 || cancelled[0] != tasks[2].RunID {
			t.Fatalf("cancelled %v", cancelled)
		}
		wi, _ := h.store.Get(ctx, h.wi.ID)
		if n := len(h.enqueuer.recorded()); passes && (n != 4 || wi.State != StateRunning) || !passes && (n != 3 || wi.State != StateBlocked || wi.ActiveStageRunID != "") {
			t.Fatalf("a winner: %v, %d runs, state %s", passes, n, wi.State)
		}
		events, _, _ := h.store.ListEvents(ctx, h.wi.ID, 0, 100, "work_item.transition")
		if !passes && (len(events) == 0 || events[len(events)-1].Payload["reason"] != "stage_timeout") {
			t.Fatalf("blocked for something else: %v", events)
		}
	}
}

func TestBestOfWhereEveryAttemptCrashedIsAFailedRun(t *testing.T) {
	ctx := context.Background()
	h, _ := bestOfHarness(t, bestOfFactory)
	crash := func(round int) {
		tasks := h.enqueuer.recorded()
		for i, task := range tasks[len(tasks)-3:] {
			if err := h.svc.OnRunTerminal(ctx, task.RunID, "failed", "", nil, "run_failed", fmt.Sprintf("the agent crashed in round %d at %d", round, i)); err != nil {
				t.Fatal(err)
			}
		}
	}
	for round := 1; round <= 3; round++ {
		if n := len(h.enqueuer.recorded()); n != 3*round {
			t.Fatalf("%d runs in round %d", n, round)
		}
		crash(round)
	}
	if wi, _ := h.store.Get(ctx, h.wi.ID); wi.State != StateBlocked || len(h.enqueuer.recorded()) != 9 {
		t.Fatalf("state %s after %d runs", wi.State, len(h.enqueuer.recorded()))
	}

	// The same crash twice stops earlier, as for a single run.
	h, _ = bestOfHarness(t, bestOfFactory)
	crash(1)
	crash(1)
	if wi, _ := h.store.Get(ctx, h.wi.ID); wi.State != StateAwaitingHuman || len(h.enqueuer.recorded()) != 6 {
		t.Fatalf("state %s after %d runs", wi.State, len(h.enqueuer.recorded()))
	}
}

// What a single run that failed its checks passes on, a bestOf stage does too.
func TestBestOfWhereEveryCheckFailedMatchesASingleRun(t *testing.T) {
	ctx := context.Background()
	routed := strings.Replace(bestOfFactory, "      to: review\n", `      to:
        - stage: end
          when: Fine.
          x-aegis: {if: {output: "verify.passed", equals: true}}
        - stage: review
          when: Risky.
          x-aegis: {if: {output: risk, gte: 5}}
`, 1)
	for name, yaml := range map[string]string{"bestOf": routed, "single": strings.Replace(routed, "        bestOf: 3\n", "", 1)} {
		h, _ := bestOfHarness(t, yaml)
		tasks := h.enqueuer.recorded()
		for i, task := range tasks {
			if err := h.svc.OnRunTerminal(ctx, task.RunID, "completed",
				fmt.Sprintf("```aegis-output\n{\"summary\":\"try %d\",\"outputs\":{\"risk\":%d}}\n```", i+1, 7-3*i),
				HarnessVerifyPayload(map[string]any{"harness_verify": map[string]any{"passed": false, "exit_code": 1, "forbidden_touched": []any{"x"}, "output_tail": "why"}}), "", ""); err != nil {
				t.Fatal(err)
			}
		}
		all := h.enqueuer.recorded()
		if len(all) != len(tasks)+1 || all[len(all)-1].Context["stage"] != "review" {
			t.Fatalf("%s: %d runs", name, len(all))
		}
		if events, _, _ := h.store.ListEvents(ctx, h.wi.ID, 0, 100, "stage.policy_violation"); len(events) != 1 {
			t.Fatalf("%s: %d policy violations", name, len(events))
		}
		if promote, _ := newestWorkspace(t, h)["promote"].(map[string]any); name == "bestOf" && promote["slot"] != "attempt-1" {
			t.Fatalf("the next stage sees the failed work of a single run too: %v", promote)
		}
	}
}
