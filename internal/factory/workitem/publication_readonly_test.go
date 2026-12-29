package workitem

import (
	"context"
	"testing"
)

const scanAndFixFactory = `schemaVersion: "0.2.0"
name: scan-and-fix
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
    to: fix
  stages:
    fix:
      worker: foreman
      prompt: Fix it.
      x-aegis:
        maxAddedLines: 200
        verifyCommands:
          - go test ./...
      to: end
    security_scan:
      worker: foreman
      prompt: Audit only.
      to: end
`

func TestReadOnlyScanCompletesWithoutPublisherWired(t *testing.T) {
	h := wifNewHarness(t, map[string]string{
		"factory.yaml":              scanAndFixFactory,
		"workers/foreman/worker.md": "---\nworkerRole: foreman\n---\nAudit.",
	})
	// Simulate gateway without AEGIS_GITHUB_TOKEN (Publish == nil).
	h.svc.cfg.Publish = nil

	ctx := context.Background()
	wi, _, err := h.svc.Create(ctx, CreateInput{
		WorkspaceID: h.wi.WorkspaceID,
		FactoryID:   h.wi.FactoryID,
		Source:      "automation",
		CreatedBy:   "usr_1",
		ActorType:   "human",
		Title:       "Manual security scan",
		Body:        "Run read-only audit",
		StartStage:  "security_scan",
		BudgetUSD:   5,
	})
	if err != nil {
		t.Fatalf("create scan work item: %v", err)
	}
	if err := h.svc.Advance(ctx, wi.ID); err != nil {
		t.Fatalf("advance scan work item: %v", err)
	}
	tasks := h.enqueuer.recorded()
	if len(tasks) == 0 {
		t.Fatal("expected security_scan run enqueued")
	}
	runID := tasks[len(tasks)-1].RunID
	if err := h.svc.OnRunTerminal(ctx, runID, "completed",
		"```aegis-output\n{\"summary\":\"clean\",\"outputs\":{\"findings\":[]}}\n```",
		nil, "", ""); err != nil {
		t.Fatalf("OnRunTerminal: %v", err)
	}
	got, err := h.svc.Get(ctx, wi.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.State != StateDone {
		t.Fatalf("read-only scan state = %q, want %q (must not block on publish_unavailable)", got.State, StateDone)
	}
}

func TestCodeChangeStillBlocksPublishUnavailableWithoutPublisher(t *testing.T) {
	h := wifNewHarness(t, map[string]string{
		"factory.yaml":              scanAndFixFactory,
		"workers/foreman/worker.md": "---\nworkerRole: foreman\n---\nFix.",
	})
	h.svc.cfg.Publish = nil

	ctx := context.Background()
	if err := h.svc.Advance(ctx, h.wi.ID); err != nil {
		t.Fatalf("advance fix work item: %v", err)
	}
	tasks := h.enqueuer.recorded()
	runID := tasks[len(tasks)-1].RunID
	sha := fullSHA(1)
	if err := h.svc.OnRunTerminal(ctx, runID, "completed",
		"```aegis-output\n{\"summary\":\"fixed bug\"}\n```",
		HarnessVerifyPayload(map[string]any{"harness_verify": map[string]any{
			"exit_code": 0, "passed": true, "diff_added": 10, "files_changed": 1,
			"base_sha": fullSHA(0), "commit_sha": sha, "tree_sha": sha,
		}}), "", ""); err != nil {
		t.Fatalf("OnRunTerminal: %v", err)
	}
	got, err := h.svc.Get(ctx, h.wi.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.State != StateBlocked {
		t.Fatalf("code-changing run without publisher state = %q, want %q", got.State, StateBlocked)
	}
}
