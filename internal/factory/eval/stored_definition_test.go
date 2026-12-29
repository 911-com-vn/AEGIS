package eval

import (
	"context"
	"testing"

	"github.com/aegis/aegis/internal/factory/definition"
)

type storedDefinition struct{ files []definition.File }

func (d storedDefinition) Snapshot(context.Context, string) (definition.Snapshot, error) {
	return definition.Snapshot{ID: "fdef_1", Files: d.files}, nil
}

func (d storedDefinition) ActiveDefinition(ctx context.Context, _ string) (definition.Snapshot, error) {
	return d.Snapshot(ctx, "")
}

// Rules added to the validator later must not stop the scorers of a factory.
func TestAStoredDefinitionStaysUsable(t *testing.T) {
	s := &Service{cfg: Config{Definitions: storedDefinition{files: []definition.File{
		{Path: "factory.yaml", Content: "schemaVersion: \"0.2.0\"\nname: f\nrepositories: []\nworkerDefaults: {}\n"},
		{Path: "workers/foreman/worker.md", Content: "---\nworkerRole: foreman\n---\nCoordinate.\n"},
		{Path: "skills/lint/SKILL.md", Content: "---\nname: other\ndescription: d\n---\nx\n"},
	}}}}
	if _, err := s.compileSnapshot(t.Context(), "fdef_1"); err != nil {
		t.Fatal(err)
	}
}
