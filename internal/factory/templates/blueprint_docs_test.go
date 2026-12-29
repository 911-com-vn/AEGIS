package templates

import (
	"os"
	"regexp"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/aegis/aegis/internal/factory/blueprint"
	"github.com/aegis/aegis/internal/factory/definition"
)

var (
	docSnippetRE = regexp.MustCompile("(?s)```yaml\n(.*?)```")
	docWorkerRE  = regexp.MustCompile(`(?m)^ +worker: (\S+)$`)
)

// Every blueprint shown to users must be valid and still show the pattern it
// is there to explain.
func TestDocumentedBlueprintsCompile(t *testing.T) {
	raw, err := os.ReadFile("../../../docs/runbooks/factory-blueprints.md")
	if err != nil {
		t.Fatal(err)
	}
	stage := func(name string, ok func(blueprint.StageSpec) bool) func(*blueprint.Compiled) bool {
		return func(c *blueprint.Compiled) bool { return ok(c.Stages[name]) }
	}
	byData := func(st blueprint.StageSpec) bool {
		for _, e := range st.To {
			if e.If == nil {
				return false
			}
		}
		return len(st.To) > 1
	}
	shows := map[string]func(*blueprint.Compiled) bool{
		"coordinate": stage("investigate", func(st blueprint.StageSpec) bool {
			return len(st.To) > 1 && st.To[0].When != "" && st.To[0].If == nil
		}),
		"route":     stage("classify", byData),
		"broadcast": stage("opinions", func(st blueprint.StageSpec) bool { return st.BestOf > 1 }),
		"tasks":     stage("work", func(st blueprint.StageSpec) bool { return byData(st) && st.To[1].Target == "work" }),
	}
	text := strings.ReplaceAll(string(raw), "\r\n", "\n")
	for _, section := range strings.Split(text, "\n## ")[1:] {
		mode, _, _ := strings.Cut(section, ":")
		check, known := shows[mode]
		if !known {
			t.Errorf("section %q explains none of the patterns", mode)
			continue
		}
		delete(shows, mode)
		snippets := docSnippetRE.FindAllStringSubmatch(section, -1)
		if len(snippets) != 1 {
			t.Errorf("%s: %d snippets, want 1", mode, len(snippets))
			continue
		}
		files := map[string]string{
			"factory.yaml": "schemaVersion: \"0.2.0\"\nname: doc\nrepositories: []\nworkerDefaults: {}\nx-aegis: {}\n" + snippets[0][1],
		}
		for _, m := range docWorkerRE.FindAllStringSubmatch(snippets[0][1], -1) {
			role := "custom"
			if m[1] == "foreman" {
				role = "foreman"
			}
			files["workers/"+m[1]+"/worker.md"] = "---\nworkerRole: " + role + "\n---\nWork.\n"
		}
		fsys := fstest.MapFS{}
		var snap definition.Snapshot
		for path, content := range files {
			fsys[path] = &fstest.MapFile{Data: []byte(content)}
			snap.Files = append(snap.Files, definition.File{Path: path, Content: content})
		}
		if res, diags := definition.Validate(fsys, definition.Options{}); !res.OK || len(diags) != 0 {
			t.Errorf("%s: %v", mode, diags)
			continue
		}
		compiled, err := blueprint.Compile(snap)
		if err != nil {
			t.Errorf("%s: %v", mode, err)
		} else if !check(compiled) {
			t.Errorf("%s: the snippet no longer shows the pattern", mode)
		}
	}
	for mode := range shows {
		t.Errorf("%s is not explained", mode)
	}
}
