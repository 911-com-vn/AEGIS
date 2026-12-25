package blueprint

import (
	"testing"

	"github.com/aegis/aegis/internal/factory/definition"
)

func TestCompileReadsEdgeConditionAndMaxEntries(t *testing.T) {
	c, err := Compile(definition.Snapshot{Files: []definition.File{
		{Path: "factory.yaml", Content: `schemaVersion: "0.2.0"
name: f
repositories:
  - owner: acme
    name: app
workerDefaults:
  model: gpt-5
blueprint:
  worker: foreman
  start:
    to: spec
  stages:
    spec:
      worker: foreman
      prompt: Write it.
      x-aegis: {maxEntries: 3}
      to:
        - stage: end
          when: Done.
          x-aegis: {if: {output: score, gte: 5}}
`},
		{Path: "workers/foreman/worker.md", Content: "---\nworkerRole: foreman\ndescription: d\n---\nYou coordinate.\n"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	st := c.Stages["spec"]
	if st.MaxEntries != 3 {
		t.Fatalf("MaxEntries=%d", st.MaxEntries)
	}
	if cond := st.To[0].If; cond == nil || cond.Output != "score" || cond.GTE == nil || *cond.GTE != 5 {
		t.Fatalf("If=%+v", st.To[0].If)
	}
}
