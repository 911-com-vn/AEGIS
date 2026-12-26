package workitem

import (
	"reflect"
	"testing"

	"github.com/aegis/aegis/internal/factory/definition"
)

func TestSvcWorkspace(t *testing.T) {
	tree := &definition.Tree{
		Factory: definition.FactoryFile{Repositories: []definition.Repository{
			{Owner: "acme", Name: "app"}, {Owner: "acme", Name: "lib"},
		}},
		Workers: map[string]definition.Worker{"impl": {Runner: "dev"}, "foreman": {}},
		Runners: map[string]definition.Runner{"dev": {SetupCommands: []string{"make deps"}}},
	}

	got := svcWorkspace(WorkItem{ID: "wi_1"}, tree, "impl")
	want := map[string]any{"work_item_id": "wi_1", "repository": "acme/app", "setup_commands": []string{"make deps"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}

	// The work item's own repository and commit, when the factory declares it.
	wi := WorkItem{ID: "wi_2", SourceRef: map[string]any{"repo": "Acme/Lib", "ref": "abc1234"}}
	got = svcWorkspace(wi, tree, "foreman")
	want = map[string]any{"work_item_id": "wi_2", "repository": "acme/lib", "ref": "abc1234"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}

	// A work item cannot pick a repository or a ref of its own.
	wi.SourceRef = map[string]any{"repo": "other/secret", "ref": "abc1234"}
	got = svcWorkspace(wi, tree, "foreman")
	want = map[string]any{"work_item_id": "wi_2", "repository": "acme/app"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	wi.SourceRef = map[string]any{"repo": "acme/app", "ref": "--upload-pack=x"}
	if _, ok := svcWorkspace(wi, tree, "foreman")["ref"]; ok {
		t.Fatal("a ref that is not a commit id must be dropped")
	}

	if svcWorkspace(wi, &definition.Tree{}, "impl") != nil {
		t.Fatal("no repository, no workspace")
	}
}
