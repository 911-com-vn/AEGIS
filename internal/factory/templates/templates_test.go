package templates

import (
	"testing"
	"testing/fstest"

	"github.com/aegis/aegis/internal/factory/blueprint"
	"github.com/aegis/aegis/internal/factory/definition"
)

func TestEveryTemplateValidatesAndCompiles(t *testing.T) {
	for _, tpl := range List() {
		rendered, err := Render(tpl.ID, "acme/app.web")
		if err != nil {
			t.Fatal(err)
		}
		fsys := fstest.MapFS{}
		var snap definition.Snapshot
		for _, f := range rendered {
			fsys[f.Path] = &fstest.MapFile{Data: f.Content}
			snap.Files = append(snap.Files, definition.File{Path: f.Path, Content: string(f.Content)})
		}
		res, diags := definition.Validate(fsys, definition.Options{})
		if !res.OK || len(diags) != 0 {
			t.Fatalf("%s: %v", tpl.ID, diags)
		}
		if _, err := blueprint.Compile(snap); err != nil {
			t.Fatalf("%s: %v", tpl.ID, err)
		}
	}
}

func TestRenderRefusesUnsafeInput(t *testing.T) {
	for _, repo := range []string{"", "acme", "acme/app\nx-aegis: {}", "a b/c", "../x"} {
		if _, err := Render("bug-fix", repo); err != ErrRepository {
			t.Errorf("%q: %v", repo, err)
		}
	}
	if _, err := Render("../bug-fix", "a/b"); err != ErrUnknown {
		t.Errorf("unknown template: %v", err)
	}
}
