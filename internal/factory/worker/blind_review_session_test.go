package worker

import (
	"context"
	"testing"

	"github.com/aegis/aegis/internal/factory/blueprint"
	"github.com/aegis/aegis/internal/factory/definition"
	"github.com/aegis/aegis/internal/factory/workitem"
)

type staticDefReader struct{ snap definition.Snapshot }

func (r staticDefReader) Snapshot(_ context.Context, _ string) (definition.Snapshot, error) {
	return r.snap, nil
}

func (r staticDefReader) ActiveDefinition(_ context.Context, _ string) (definition.Snapshot, error) {
	return r.snap, nil
}

func TestPrepareBlindReviewIsolatesSessionIDPerStageRun(t *testing.T) {
	snap := definition.Snapshot{
		ID:        "fdef_1",
		FactoryID: "fac_1",
		Files: []definition.File{
			{
				Path: "factory.yaml",
				Content: `schemaVersion: "0.2.0"
name: demo
workerDefaults:
  x-aegis:
    engine: claude
    model: sonnet
`,
			},
			{
				Path: "workers/reviewer/worker.md",
				Content: `---
workerRole: review
description: Reviewer worker
---
Review the diff carefully.
`,
			},
		},
	}
	svc := &Service{
		Definitions:   staticDefReader{snap: snap},
		WorkspaceMode: "cloud",
	}
	wi := workitem.WorkItem{
		ID:                   "wi_123",
		WorkspaceID:          "ws_1",
		FactoryID:            "fac_1",
		DefinitionSnapshotID: "fdef_1",
		Title:                "Fix bug",
		CreatedBy:            "usr_a",
	}

	// Normal (full) mode produces identical SessionID across attempts for same (wi, scope, worker).
	fullA, err := svc.Prepare(t.Context(), workitem.StageRequest{
		WorkItem:   wi,
		StageName:  "implement",
		StageRunID: "sr_1",
		RunID:      "run_1",
		StageSpec:  blueprint.StageSpec{Worker: "reviewer", Prompt: "do work", ContextMode: "full"},
		Context:    map[string]any{"scope_path": "main"},
	})
	if err != nil {
		t.Fatalf("Prepare fullA: %v", err)
	}
	fullB, err := svc.Prepare(t.Context(), workitem.StageRequest{
		WorkItem:   wi,
		StageName:  "implement",
		StageRunID: "sr_2",
		RunID:      "run_2",
		StageSpec:  blueprint.StageSpec{Worker: "reviewer", Prompt: "do work", ContextMode: "full"},
		Context:    map[string]any{"scope_path": "main"},
	})
	if err != nil {
		t.Fatalf("Prepare fullB: %v", err)
	}
	if fullA.SessionID != fullB.SessionID {
		t.Fatalf("full mode SessionID changed across attempts: %q vs %q", fullA.SessionID, fullB.SessionID)
	}

	// blind_review mode MUST produce a distinct SessionID per StageRunID and never match full mode.
	blindA, err := svc.Prepare(t.Context(), workitem.StageRequest{
		WorkItem:   wi,
		StageName:  "review",
		StageRunID: "sr_3",
		RunID:      "run_3",
		StageSpec:  blueprint.StageSpec{Worker: "reviewer", Prompt: "review diff", ContextMode: "blind_review"},
		Context:    map[string]any{"scope_path": "main", "context_mode": "blind_review"},
	})
	if err != nil {
		t.Fatalf("Prepare blindA: %v", err)
	}
	blindB, err := svc.Prepare(t.Context(), workitem.StageRequest{
		WorkItem:   wi,
		StageName:  "review",
		StageRunID: "sr_4",
		RunID:      "run_4",
		StageSpec:  blueprint.StageSpec{Worker: "reviewer", Prompt: "review diff", ContextMode: "blind_review"},
		Context:    map[string]any{"scope_path": "main", "context_mode": "blind_review"},
	})
	if err != nil {
		t.Fatalf("Prepare blindB: %v", err)
	}
	if blindA.SessionID == fullA.SessionID {
		t.Fatalf("blind_review SessionID collided with full mode: %q", blindA.SessionID)
	}
	if blindA.SessionID == blindB.SessionID {
		t.Fatalf("blind_review SessionID reused across attempts: %q", blindA.SessionID)
	}
}
