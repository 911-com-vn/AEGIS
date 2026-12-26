package plan

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/aegis/aegis/internal/factory/definition"
	"github.com/aegis/aegis/internal/factory/templates"
	"github.com/aegis/aegis/internal/factory/worker"
)

// untouchable panics on any call, so a dry run that records something fails.
type untouchable struct{ worker.Store }

func TestBuildWarnsWhenNoNodeCanRun(t *testing.T) {
	rendered, err := templates.Render("spec-implement-review", "acme/app")
	if err != nil {
		t.Fatal(err)
	}
	snap := definition.Snapshot{ID: "fdef_1", FactoryID: "fac_1", WorkspaceID: "ws_1"}
	for _, f := range rendered {
		snap.Files = append(snap.Files, definition.File{Path: f.Path, Content: string(f.Content)})
	}
	got, err := Build(context.Background(), snap, &worker.Service{Store: untouchable{}}, func([]string, string, string) error {
		return errors.New("no node")
	})
	if err != nil {
		t.Fatal(err)
	}
	// Three stages, and no foreman: every conditional edge tests an output.
	if len(got.Stages) != 3 || got.Foreman != nil || len(got.Warnings) != 3 || !strings.Contains(got.Warnings[0], "no node") {
		t.Fatalf("%+v", got)
	}
}
