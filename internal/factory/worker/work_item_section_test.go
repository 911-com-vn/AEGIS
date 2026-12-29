package worker

import (
	"strings"
	"testing"

	"github.com/aegis/aegis/internal/factory/blueprint"
	"github.com/aegis/aegis/internal/factory/definition"
	"github.com/aegis/aegis/internal/factory/workitem"
)

func TestPrepareAddsTheWorkItemEvenWhenContextNamesIt(t *testing.T) {
	snap := definition.Snapshot{ID: "fdef_1", FactoryID: "fac_1", Files: []definition.File{
		{Path: "factory.yaml", Content: "schemaVersion: \"0.2.0\"\nname: demo\nworkerDefaults:\n  x-aegis:\n    engine: claude\n    model: sonnet\n"},
		{Path: "workers/coder/worker.md", Content: "---\nworkerRole: implement\ndescription: Coder\n---\nWrite code.\n"},
	}}
	svc := &Service{Definitions: staticDefReader{snap: snap}, WorkspaceMode: "cloud"}
	prepare := func(kind, prompt string) string {
		t.Helper()
		inv, err := svc.Prepare(t.Context(), workitem.StageRequest{
			WorkItem:  workitem.WorkItem{ID: "wi_123", WorkspaceID: "ws_1", FactoryID: "fac_1", DefinitionSnapshotID: "fdef_1", Title: "Fix the login", Body: "It hangs."},
			StageName: "fix", StageRunID: "sr_1", RunID: "run_1", Kind: kind,
			StageSpec: blueprint.StageSpec{Worker: "coder", Prompt: prompt},
		})
		if err != nil {
			t.Fatal(err)
		}
		return inv.Prompt
	}

	// The branch of an earlier stage carries the ID of the work item.
	got := prepare(workitem.KindStage, "Fix it.\n\nEarlier stages:\nbranch aegis/wi_123")
	for _, want := range []string{"## Work Item", "It hangs.", "```aegis-output"} {
		if !strings.Contains(got, want) {
			t.Errorf("prompt lacks %q:\n%s", want, got)
		}
	}
	// The foreman answers in another format, and its prompt has the work item.
	if got := prepare(workitem.KindForemanTurn, "You are the foreman."); strings.Contains(got, "## Work Item") {
		t.Errorf("foreman prompt got a second work item section:\n%s", got)
	}
}
