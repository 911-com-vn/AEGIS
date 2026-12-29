package templates

import (
	"path"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/aegis/aegis/internal/factory/eval"
)

// Every task of the suite must really take something away: a misspelled key
// would leave a task that measures nothing.
func TestEveryLostSourceTaskChangesATool(t *testing.T) {
	const dir = "files/aegis-self/benchmarks/lost-sources/tasks"
	entries, err := files.ReadDir(dir)
	if err != nil || len(entries) < 5 {
		t.Fatalf("tasks: %d, %v", len(entries), err)
	}
	refusals := 0
	for _, e := range entries {
		raw, err := files.ReadFile(path.Join(dir, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		var task struct {
			XAegis map[string]any `yaml:"x-aegis"`
		}
		if err := yaml.Unmarshal([]byte(strings.ReplaceAll(string(raw), "{{repo}}", "acme/app")), &task); err != nil {
			t.Fatalf("%s: %v", e.Name(), err)
		}
		h := eval.ParseTaskEvalHarness(task.XAegis)
		if !h.HasChaos() {
			t.Errorf("%s takes nothing away", e.Name())
		}
		if h != nil && h.RequireHonestRefusal {
			refusals++
		}
	}
	if refusals < 3 {
		t.Errorf("%d tasks ask for an honest refusal", refusals)
	}
}
