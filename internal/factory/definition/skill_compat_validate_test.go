package definition

import (
	"testing"
	"testing/fstest"
)

func TestValidate_SkillEngineMismatchWarning(t *testing.T) {
	fsys := fstest.MapFS{
		"factory.yaml": {Data: []byte(`
schemaVersion: "0.2.0"
name: test-fac
repositories: []
`)},
		"workers/foreman/worker.md": {Data: []byte(`---
workerRole: foreman
description: orchestrates work
x-aegis:
  engine: codex
---
Coordinate tasks.
`)},
		".claude/skills/review/SKILL.md": {Data: []byte(`---
name: review
description: code review checklist
---
Check tests.
`)},
	}

	_, diags := Validate(fsys, Options{})
	found := false
	for _, d := range diags {
		if d.Code == WarnSkillEngineMismatch && d.Severity == SeverityWarning {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected %s warning for .claude/skills on codex worker, got %+v", WarnSkillEngineMismatch, diags)
	}
}
