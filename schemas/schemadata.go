// Package schemadata exposes raw bytes of the JSON Schemas in this directory.
// It exists so callers in other packages can consume the schema files via
// go:embed without violating the rule that embed patterns may not contain
// `..` — files in other directories cannot reach /schemas/envelope.v1.json
// with a relative embed pattern.
package schemadata

import _ "embed"

// EnvelopeV1JSON is the raw bytes of envelope.v1.json (arch §5.1).
//
//go:embed envelope.v1.json
var EnvelopeV1JSON []byte
