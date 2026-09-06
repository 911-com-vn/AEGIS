// Package integration contains cross-package and external-dependency tests.
// These tests use real schema files from /schemas and real JSON Schema validators
// to enforce constraints that Go's encoding/json cannot enforce on its own
// (required, additionalProperties, patterns).
package integration

import (
	"testing"

	jsonschema "github.com/kaptinlin/jsonschema"

	schemadata "github.com/aegis/aegis/schemas"
)

// envelopeSchemaJSON is loaded from the schemas package because Go's
// go:embed directive does not allow `..` in its pattern (it would have to
// traverse up from tests/integration/ to reach /schemas). The actual embed
// lives in schemas/schemadata.go so the embed pattern is just `envelope.v1.json`.
// The directory's package name is `schemadata` (see schemas/schemadata.go) —
// hence the import alias.
var envelopeSchemaJSON = schemadata.EnvelopeV1JSON

// compileEnvelopeSchema compiles the embedded envelope schema once per call.
// Each test calls this so failures point clearly at the test, not shared state.
func compileEnvelopeSchema(t *testing.T) *jsonschema.Schema {
	t.Helper()
	schema, err := jsonschema.NewCompiler().Compile(envelopeSchemaJSON)
	if err != nil {
		t.Fatalf("compile envelope schema: %v", err)
	}
	return schema
}

func TestEnvelopeSchema_AcceptsValidEnvelope(t *testing.T) {
	schema := compileEnvelopeSchema(t)

	valid := map[string]any{
		"schema_version": "1.0",
		"event_id":       "evt_01J7Z8Q2N0ABCDEFGHJKMNPQRS",
		"seq":            1428,
		"occurred_at":    "2026-09-06T14:22:19.482Z",
		"tenant_id":      "tnt_acme",
		"workspace_id":   "ws_main",
		"type":           "run.output.delta",
		"data":           map[string]any{"chunk": "hello"},
	}

	result := schema.Validate(valid)
	if !result.IsValid() {
		t.Fatalf("expected valid envelope, got errors: %v", result.DetailedErrors())
	}
}

func TestEnvelopeSchema_RejectsMissingRequired(t *testing.T) {
	schema := compileEnvelopeSchema(t)

	// schema_version is omitted on purpose; the schema lists it in `required`.
	invalid := map[string]any{
		"event_id":     "evt_01J7Z8Q2N0ABCDEFGHJKMNPQRS",
		"seq":          1,
		"occurred_at":  "2026-09-06T14:22:19.482Z",
		"tenant_id":    "tnt_acme",
		"workspace_id": "ws_main",
		"type":         "run.output.delta",
	}

	result := schema.Validate(invalid)
	if result.IsValid() {
		t.Fatal("expected validation error for missing schema_version, got none")
	}
}

func TestEnvelopeSchema_T8ForwardCompat(t *testing.T) {
	// T8: consumers must NOT reject envelopes with extra top-level fields.
	// additionalProperties: true in the schema enforces forward-compatibility.
	schema := compileEnvelopeSchema(t)

	withExtra := map[string]any{
		"schema_version":  "1.0",
		"event_id":        "evt_01J7Z8Q2N0ABCDEFGHJKMNPQRS",
		"seq":             1,
		"occurred_at":     "2026-09-06T14:22:19.482Z",
		"tenant_id":       "tnt_acme",
		"workspace_id":    "ws_main",
		"type":            "run.output.delta",
		"future_field_x":  "future-value",
		"future_field_y2": 42,
	}

	result := schema.Validate(withExtra)
	if !result.IsValid() {
		t.Fatalf("T8: extra top-level fields must be accepted, got: %v", result.DetailedErrors())
	}
}
