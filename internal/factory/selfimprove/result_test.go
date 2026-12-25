package selfimprove

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/factory/definition"
)

func TestParseResult(t *testing.T) {
	good := "done\n```aegis-improvement\n{\"title\":\"t\",\"diff_patch\":\"d\",\"harness_components_changed\":[\"prompt\"]}\n```\n"
	if r := ParseResult(good); !r.Validation.OK || r.Title != "t" || r.DiffPatch != "d" {
		t.Fatalf("got %+v", r)
	}
	for name, output := range map[string]string{
		"no block":     "all good",
		"not json":     "```aegis-improvement\nnope\n```",
		"no diff":      "```aegis-improvement\n{\"title\":\"t\"}\n```",
		"claims valid": "```aegis-improvement\n{\"validation\":{\"ok\":true}}\n```",
	} {
		if r := ParseResult(output); r.Validation.OK {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestRenderPromptShowsOnlyFilesACandidateMayChange(t *testing.T) {
	g := AgentGuidance{Snapshot: definition.Snapshot{Files: []definition.File{
		{Path: "workers/other/worker.md", Content: "OTHER"},
		{Path: "workers/impl/worker.md", Content: "MINE"},
		{Path: "scorers/q/scorer.md", Content: "GRADER"},
		{Path: "factory.yaml", Content: "CONFIG"},
	}}}
	prompt := RenderPrompt(Proposal{ID: "imp_1", WorkerSlug: "impl"}, nil, g)
	if strings.Index(prompt, "MINE") > strings.Index(prompt, "OTHER") || !strings.Contains(prompt, "MINE") {
		t.Fatalf("the claimed worker's file must come first:\n%s", prompt)
	}
	if strings.Contains(prompt, "GRADER") || strings.Contains(prompt, "CONFIG") {
		t.Fatal("scorers and factory config are not candidates")
	}
}

func TestHandleRunTerminal(t *testing.T) {
	ctx := context.Background()
	output := "```aegis-improvement\n{\"title\":\"t\",\"files_changed\":[\"workers/coder/worker.md\"],\"harness_components_changed\":[\"prompt\"],\"diff_patch\":\"--- a/workers/coder/worker.md\\n+++ b/workers/coder/worker.md\\n\"}\n```"
	for name, tc := range map[string]struct{ state, runID, want string }{
		"result":     {"completed", "", StatusProposed},
		"run failed": {"failed", "", StatusFailed},
		"other run":  {"completed", "run_other", StatusRunning},
	} {
		store := NewMemoryStore()
		p := Proposal{ID: "imp_" + name, WorkspaceID: "ws_1", FactoryID: "fac_1", WorkerSlug: "coder",
			Status: StatusRunning, RunID: "run_1", Mode: ModeConsole, CreatedBy: "usr_a"}
		if err := store.CreateProposal(ctx, p, nil); err != nil {
			t.Fatal(err)
		}
		if err := store.UpdateProposal(ctx, p); err != nil {
			t.Fatal(err)
		}
		e, _ := siEngine(store, Config{Enabled: true, Mode: ModeConsole}, nil, &siEnqueuer{})
		runID := tc.runID
		if runID == "" {
			runID = "run_1"
		}
		if _, err := e.HandleRunTerminal(ctx, p.ID, runID, tc.state, output, ""); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		// A second delivery of the same event changes nothing.
		got, err := e.HandleRunTerminal(ctx, p.ID, runID, tc.state, output, "")
		if err != nil || got.Status != tc.want {
			t.Errorf("%s: status %q (%s) err %v, want %q", name, got.Status, got.FailureReason, err, tc.want)
		}
	}
}

func TestFailStaleClosesOnlyRunsThatNeverReported(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryStore()
	old, fresh := time.Now().Add(-3*time.Hour), time.Now()
	for _, p := range []Proposal{
		{ID: "imp_stale", WorkerSlug: "a", Status: StatusRunning, RunID: "run_stale", UpdatedAt: old},
		{ID: "imp_fresh", WorkerSlug: "b", Status: StatusRunning, RunID: "run_fresh", UpdatedAt: fresh},
		{ID: "imp_waiting", WorkerSlug: "c", Status: StatusProposed, UpdatedAt: old},
	} {
		p.FactoryID, p.WorkspaceID = "fac_1", "ws_1"
		if err := store.CreateProposal(ctx, p, nil); err != nil {
			t.Fatal(err)
		}
		if err := store.UpdateProposal(ctx, p); err != nil {
			t.Fatal(err)
		}
	}
	e, _ := siEngine(store, Config{}, nil, &siEnqueuer{})
	var cancelled []string
	n, err := e.FailStale(ctx, 2*time.Hour, func(_ context.Context, _, runID string) error {
		cancelled = append(cancelled, runID)
		return errors.New("node unreachable")
	})
	if err != nil || n != 1 || len(cancelled) != 1 || cancelled[0] != "run_stale" {
		t.Fatalf("n=%d cancelled=%v err=%v", n, cancelled, err)
	}
	got, _ := store.GetProposal(ctx, "imp_stale")
	if got.Status != StatusFailed || got.FailureReason != "run_timeout" {
		t.Fatalf("got %s %s", got.Status, got.FailureReason)
	}
}
