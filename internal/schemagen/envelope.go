// Package schemagen provides Go types matching the JSON Schemas in /schemas.
// These are hand-written to match the schemas. Codegen deferred to F+
// per ADR-0001.
package schemagen

import (
	"encoding/json"
	"time"
)

// Envelope is the wire format for every event on the bus (arch §5.1).
// Field names mirror the JSON Schema in /schemas/envelope.v1.json.
// Data is held as RawMessage so unknown event-type payloads pass through
// without forcing this type to know every event variant.
type Envelope struct {
	SchemaVersion string          `json:"schema_version"`
	EventID       string          `json:"event_id"`
	Seq           int64           `json:"seq"`
	OccurredAt    time.Time       `json:"occurred_at"`
	TenantID      string          `json:"tenant_id"`
	WorkspaceID   string          `json:"workspace_id"`
	TaskID        string          `json:"task_id,omitempty"`
	RunID         string          `json:"run_id,omitempty"`
	NodeID        string          `json:"node_id,omitempty"`
	Type          string          `json:"type"`
	Data          json.RawMessage `json:"data,omitempty"`
}
