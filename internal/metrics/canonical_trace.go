package metrics

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"time"
)

// DF-21: Provider-neutral canonical tracing with deterministic derived IDs and
// explicit `uncertain` delivery status (inspired by Dify services/tracing/canonical.py).

type SpanKind string

const (
	SpanKindLLM       SpanKind = "LLM"
	SpanKindRetriever SpanKind = "RETRIEVER"
	SpanKindTool      SpanKind = "TOOL"
	SpanKindAgent     SpanKind = "AGENT"
)

type DeliveryStatus string

const (
	DeliveryPending   DeliveryStatus = "pending"
	DeliveryExporting DeliveryStatus = "exporting"
	DeliveryAcked     DeliveryStatus = "acked"
	DeliveryFailed    DeliveryStatus = "failed"
	DeliveryUncertain DeliveryStatus = "uncertain"

	DefaultTraceDeliveryLease = 120 * time.Second
)

// ErrUncertainRequiresAck prevents blind resends of timed-out trace exports
// that may have already been ingested by Langfuse/OTel/Datadog.
var ErrUncertainRequiresAck = errors.New("trace_export_uncertain_requires_ack")

// TraceIDFor deterministically derives a 16-byte (32 hex char) W3C trace ID.
func TraceIDFor(rootID string) string {
	sum := sha256.Sum256([]byte("aegis:trace:" + rootID))
	return hex.EncodeToString(sum[:16])
}

// SpanIDFor deterministically derives an 8-byte (16 hex char) W3C span ID.
func SpanIDFor(traceID, unitKey string) string {
	sum := sha256.Sum256([]byte("aegis:span:" + traceID + ":" + unitKey))
	return hex.EncodeToString(sum[:8])
}

type CanonicalSpan struct {
	TraceID      string         `json:"trace_id"`
	SpanID       string         `json:"span_id"`
	ParentSpanID string         `json:"parent_span_id,omitempty"`
	Name         string         `json:"name"`
	Kind         SpanKind       `json:"kind"`
	Status       string         `json:"status"` // ok | error
	Attributes   map[string]any `json:"attributes,omitempty"`
	StartedAt    time.Time      `json:"started_at"`
	EndedAt      time.Time      `json:"ended_at"`
}

// MarkStaleExporting transitions an expired exporting intent to uncertain
// instead of automatically retrying.
func MarkStaleExporting(status DeliveryStatus, leaseUntil, now time.Time) DeliveryStatus {
	if status == DeliveryExporting && !leaseUntil.IsZero() && now.After(leaseUntil) {
		return DeliveryUncertain
	}
	return status
}

// CanRetryDelivery blocks blind automatic retry when status is uncertain.
func CanRetryDelivery(status DeliveryStatus, operatorAckDuplicates bool) error {
	if status == DeliveryUncertain && !operatorAckDuplicates {
		return ErrUncertainRequiresAck
	}
	return nil
}
