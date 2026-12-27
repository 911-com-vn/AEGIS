package definition

import (
	"testing"
	"testing/fstest"
)

func TestOvernightXAegisValidationAndBlindReviewWarning(t *testing.T) {
	validFS := fstest.MapFS{
		"factory.yaml": &fstest.MapFile{Data: []byte(`schemaVersion: "0.2.0"
name: overnight-valid
repositories:
  - owner: acme
    name: app
workerDefaults: {}
blueprint:
  worker: foreman
  start:
    to: implement
  stages:
    implement:
      worker: implement
      prompt: Build.
      x-aegis:
        verifyCommands:
          - "npm run typecheck"
          - "npm test"
        verifyTimeoutSec: 300
        maxAddedLines: 1500
        forbiddenPaths:
          - "db/migrations/**"
          - ".env*"
      to: review
    review:
      worker: review
      prompt: Review.
      x-aegis:
        contextMode: blind_review
      to: end
`)},
		"workers/foreman/worker.md":   &fstest.MapFile{Data: []byte("---\nworkerRole: foreman\n---\nCoord.")},
		"workers/implement/worker.md": &fstest.MapFile{Data: []byte("---\nworkerRole: implement\n---\nImpl.")},
		"workers/review/worker.md":    &fstest.MapFile{Data: []byte("---\nworkerRole: review\nx-aegis:\n  profile: readonly\n---\nRev.")},
	}
	res, diags := Validate(validFS, Options{})
	if !res.OK || len(diags) != 0 {
		t.Fatalf("expected clean validation, got ok=%v diags=%v", res.OK, diags)
	}

	// Blind review without readonly profile emits W0540_BLIND_REVIEW_NOT_READONLY warning (still valid).
	warnFS := fstest.MapFS{
		"factory.yaml":                validFS["factory.yaml"],
		"workers/foreman/worker.md":   validFS["workers/foreman/worker.md"],
		"workers/implement/worker.md": validFS["workers/implement/worker.md"],
		"workers/review/worker.md":    &fstest.MapFile{Data: []byte("---\nworkerRole: review\n---\nRev.")},
	}
	resW, diagsW := Validate(warnFS, Options{})
	if !resW.OK {
		t.Fatalf("expected warning-only validation to succeed, got %v", diagsW)
	}
	foundWarn := false
	for _, d := range diagsW {
		if d.Code == WarnBlindReviewNotReadonly && d.Severity == SeverityWarning {
			foundWarn = true
		}
	}
	if !foundWarn {
		t.Fatalf("expected %s warning, got %v", WarnBlindReviewNotReadonly, diagsW)
	}

	// Reject forbiddenPaths traversal and invalid maxAddedLines.
	badFS := fstest.MapFS{
		"factory.yaml": &fstest.MapFile{Data: []byte(`schemaVersion: "0.2.0"
name: overnight-bad
repositories:
  - owner: acme
    name: app
workerDefaults: {}
blueprint:
  worker: foreman
  start:
    to: implement
  stages:
    implement:
      worker: implement
      prompt: Build.
      x-aegis:
        maxAddedLines: 0
        forbiddenPaths:
          - "../etc/passwd"
        contextMode: invalid_mode
      to: end
`)},
		"workers/foreman/worker.md":   validFS["workers/foreman/worker.md"],
		"workers/implement/worker.md": validFS["workers/implement/worker.md"],
	}
	resB, diagsB := Validate(badFS, Options{})
	if resB.OK || len(diagsB) < 3 {
		t.Fatalf("expected >=3 validation errors, got ok=%v diags=%v", resB.OK, diagsB)
	}
}
