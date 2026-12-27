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

func TestOvernightWave2TicketContractAndShiftWindowValidation(t *testing.T) {
	validFS := fstest.MapFS{
		"factory.yaml": &fstest.MapFile{Data: []byte(`schemaVersion: "0.2.0"
name: night-ops
repositories:
  - owner: acme
    name: app
workerDefaults: {}
x-aegis:
  ticketContract:
    mode: strict
    onMissing: park_human
  shiftWindow:
    timezone: UTC
    dispatchStart: "22:30"
    dispatchCutoff: "06:30"
    weekdaysOnly: true
blueprint:
  worker: foreman
  start:
    to: implement
  stages:
    implement:
      worker: implement
      prompt: Build.
      to: end
`)},
		"workers/foreman/worker.md":   &fstest.MapFile{Data: []byte("---\nworkerRole: foreman\n---\nCoord.")},
		"workers/implement/worker.md": &fstest.MapFile{Data: []byte("---\nworkerRole: implement\n---\nImpl.")},
	}
	res, diags := Validate(validFS, Options{})
	if !res.OK || len(diags) != 0 {
		t.Fatalf("expected clean Wave 2 validation, got ok=%v diags=%v", res.OK, diags)
	}

	badFS := fstest.MapFS{
		"factory.yaml": &fstest.MapFile{Data: []byte(`schemaVersion: "0.2.0"
name: night-ops-bad
repositories:
  - owner: acme
    name: app
workerDefaults: {}
x-aegis:
  ticketContract:
    mode: bogus
    onMissing: bogus
  shiftWindow:
    timezone: Invalid/Zone
    dispatchStart: "25:99"
blueprint:
  worker: foreman
  start:
    to: implement
  stages:
    implement:
      worker: implement
      prompt: Build.
      to: end
`)},
		"workers/foreman/worker.md":   validFS["workers/foreman/worker.md"],
		"workers/implement/worker.md": validFS["workers/implement/worker.md"],
	}
	resB, diagsB := Validate(badFS, Options{})
	if resB.OK || len(diagsB) < 4 {
		t.Fatalf("expected >=4 Wave 2 validation errors, got ok=%v diags=%v", resB.OK, diagsB)
	}
}

func TestOvernightWave3BestOfValidation(t *testing.T) {
	validFS := fstest.MapFS{
		"factory.yaml": &fstest.MapFile{Data: []byte(`schemaVersion: "0.2.0"
name: bestof-ok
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
      prompt: Solve.
      x-aegis:
        bestOf: 3
        bestOfWhenComplexity: hard
      to: end
`)},
		"workers/foreman/worker.md":   &fstest.MapFile{Data: []byte("---\nworkerRole: foreman\n---\nCoord.")},
		"workers/implement/worker.md": &fstest.MapFile{Data: []byte("---\nworkerRole: implement\n---\nImpl.")},
	}
	res, diags := Validate(validFS, Options{})
	if !res.OK || len(diags) != 0 {
		t.Fatalf("expected clean Wave 3 validation, got ok=%v diags=%v", res.OK, diags)
	}

	badFS := fstest.MapFS{
		"factory.yaml": &fstest.MapFile{Data: []byte(`schemaVersion: "0.2.0"
name: bestof-bad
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
      prompt: Solve.
      x-aegis:
        bestOf: 5
        bestOfWhenComplexity: extreme
      to: end
`)},
		"workers/foreman/worker.md":   validFS["workers/foreman/worker.md"],
		"workers/implement/worker.md": validFS["workers/implement/worker.md"],
	}
	resB, diagsB := Validate(badFS, Options{})
	if resB.OK || len(diagsB) < 2 {
		t.Fatalf("expected >=2 Wave 3 validation errors, got ok=%v diags=%v", resB.OK, diagsB)
	}
}
