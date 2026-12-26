package definition

import (
	"testing"
	"testing/fstest"
)

func TestValidateEdgeConditions(t *testing.T) {
	validate := func(start, edge, stage string) bool {
		if start == "" {
			start = "    to: spec"
		}
		fsys := minimalValidFS()
		fsys["factory.yaml"] = &fstest.MapFile{Data: append(fsys["factory.yaml"].Data, []byte(`
blueprint:
  worker: foreman
  start:
`+start+`
  stages:
    spec:
      worker: foreman
      prompt: Write it.
`+stage+`
      to:
        - stage: end
          when: Done.
`+edge+`
`)...)}
		res, _ := Validate(fsys, Options{})
		return res.OK
	}

	for _, ok := range []string{
		"", "          x-aegis: {if: {output: ok, equals: true}}", "          x-aegis: {if: {output: score, gte: 0.5}}",
	} {
		if !validate("", ok, "") {
			t.Errorf("edge %q should be valid", ok)
		}
	}
	if !validate("    to:\n      - stage: spec\n        when: Always.", "", "") {
		t.Error("a conditional start edge without x-aegis should be valid")
	}
	for _, bad := range []string{
		"{if: {output: ok}}", "{if: {equals: true}}", "{if: {output: score, gte: high}}",
		"{if: {output: ok, equals: [1]}}", "{if: {output: ok, equals: 1, gte: 1}}", "{when: x}",
	} {
		if validate("", "          x-aegis: "+bad, "") {
			t.Errorf("edge x-aegis %s should be rejected", bad)
		}
	}
	if validate("    to:\n      - stage: spec\n        when: Always.\n        x-aegis: {if: {output: ok, equals: true}}", "", "") {
		t.Error("a start edge condition should be rejected")
	}
	if !validate("", "", "      x-aegis: {maxEntries: 3}") {
		t.Error("maxEntries 3 should be valid")
	}
	for _, bad := range []string{"0", "11", "two"} {
		if validate("", "", "      x-aegis: {maxEntries: "+bad+"}") {
			t.Errorf("maxEntries %s should be rejected", bad)
		}
	}
}
