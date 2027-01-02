package metrics

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"
)

// OTLPConfig configures the OpenTelemetry GenAI OTLP/HTTP trace exporter
// (compatible with Arize Phoenix, Langfuse, Grafana Tempo, and Datadog).
type OTLPConfig struct {
	Endpoint      string
	AuthHeader    string
	ServiceName   string
	BatchInterval time.Duration
	Timeout       time.Duration
}

// OTLPConfigFromEnv loads OTLP exporter settings from environment variables.
func OTLPConfigFromEnv() OTLPConfig {
	interval := 10 * time.Second
	if raw := strings.TrimSpace(os.Getenv("AEGIS_OTLP_BATCH_INTERVAL_SEC")); raw != "" {
		if sec, err := strconv.Atoi(raw); err == nil && sec >= 2 {
			interval = time.Duration(sec) * time.Second
		}
	}
	svc := strings.TrimSpace(os.Getenv("AEGIS_OTLP_SERVICE_NAME"))
	if svc == "" {
		svc = "aegis-gateway"
	}
	return OTLPConfig{
		Endpoint:      strings.TrimSpace(os.Getenv("AEGIS_OTLP_ENDPOINT")),
		AuthHeader:    strings.TrimSpace(os.Getenv("AEGIS_OTLP_AUTH_HEADER")),
		ServiceName:   svc,
		BatchInterval: interval,
		Timeout:       10 * time.Second,
	}
}

// Enabled reports whether an OTLP endpoint is configured.
func (c OTLPConfig) Enabled() bool { return c.Endpoint != "" }

// RunTraceInput is a decoupled projection of a completed run so internal/metrics
// has zero dependency on internal/cluster (preserving R15 zero import cycles).
type RunTraceInput struct {
	RunID         string
	WorkspaceID   string
	NodeID        string
	Engine        string
	Model         string
	Lane          string
	Status        string
	PromptPreview string
	StartedAt     time.Time
	EndedAt       time.Time
	DurationMs    int64
	CostUSD       float64
	InputTokens   int64
	OutputTokens  int64
	CacheReadToks int64
}

// BuildRunSpanTree constructs a 2-level OpenTelemetry GenAI + OpenInference
// span tree (root AGENT span + child LLM execution span) for a completed run.
func BuildRunSpanTree(in RunTraceInput) []CanonicalSpan {
	traceID := TraceIDFor(in.RunID)
	rootSpanID := SpanIDFor(traceID, "run:root")
	llmSpanID := SpanIDFor(traceID, "run:llm")

	end := in.EndedAt.UTC()
	if end.IsZero() {
		end = time.Now().UTC()
	}
	start := in.StartedAt.UTC()
	if start.IsZero() {
		if in.DurationMs > 0 {
			start = end.Add(-time.Duration(in.DurationMs) * time.Millisecond)
		} else {
			start = end.Add(-time.Second)
		}
	}
	status := "ok"
	if strings.EqualFold(in.Status, "ERROR") || strings.EqualFold(in.Status, "FAILED") || strings.EqualFold(in.Status, "ORPHANED") {
		status = "error"
	}

	rootAttrs := map[string]any{
		"openinference.span.kind": "AGENT",
		"gen_ai.system":           in.Engine,
		"gen_ai.operation.name":   "invoke_agent",
		"aegis.run_id":            in.RunID,
		"aegis.workspace_id":      in.WorkspaceID,
		"aegis.node_id":           in.NodeID,
		"aegis.lane":              in.Lane,
		"aegis.status":            in.Status,
	}
	if in.PromptPreview != "" {
		rootAttrs["input.value"] = in.PromptPreview
	}

	llmAttrs := map[string]any{
		"openinference.span.kind": "LLM",
		"gen_ai.system":           in.Engine,
		"gen_ai.operation.name":   "chat",
		"aegis.run_id":            in.RunID,
		"aegis.node_id":           in.NodeID,
	}
	if in.Model != "" {
		llmAttrs["gen_ai.request.model"] = in.Model
		llmAttrs["llm.model_name"] = in.Model
	}
	if in.InputTokens > 0 {
		llmAttrs["gen_ai.usage.input_tokens"] = in.InputTokens
		llmAttrs["llm.token_count.prompt"] = in.InputTokens
	}
	if in.OutputTokens > 0 {
		llmAttrs["gen_ai.usage.output_tokens"] = in.OutputTokens
		llmAttrs["llm.token_count.completion"] = in.OutputTokens
	}
	if in.CacheReadToks > 0 {
		llmAttrs["gen_ai.usage.cache_read_input_tokens"] = in.CacheReadToks
	}
	if in.CostUSD > 0 {
		llmAttrs["gen_ai.usage.cost_usd"] = in.CostUSD
	}

	return []CanonicalSpan{
		{
			TraceID:    traceID,
			SpanID:     rootSpanID,
			Name:       fmt.Sprintf("aegis.run.%s", nonEmpty(in.Engine, "agent")),
			Kind:       SpanKindAgent,
			Status:     status,
			Attributes: rootAttrs,
			StartedAt:  start,
			EndedAt:    end,
		},
		{
			TraceID:      traceID,
			SpanID:       llmSpanID,
			ParentSpanID: rootSpanID,
			Name:         fmt.Sprintf("%s.execute", nonEmpty(in.Engine, "llm")),
			Kind:         SpanKindLLM,
			Status:       status,
			Attributes:   llmAttrs,
			StartedAt:    start,
			EndedAt:      end,
		},
	}
}

func nonEmpty(v, fallback string) string {
	if strings.TrimSpace(v) != "" {
		return v
	}
	return fallback
}

// BuildOTLPPayload encodes CanonicalSpans into standard OTLP/HTTP JSON
// (ExportTraceServiceRequest) accepted by Arize Phoenix, Langfuse, and Tempo.
func BuildOTLPPayload(serviceName string, spans []CanonicalSpan) ([]byte, error) {
	if serviceName == "" {
		serviceName = "aegis-gateway"
	}
	otlpSpans := make([]map[string]any, 0, len(spans))
	for _, s := range spans {
		attrs := make([]map[string]any, 0, len(s.Attributes)+1)
		hasOI := false
		for k, v := range s.Attributes {
			if k == "openinference.span.kind" {
				hasOI = true
			}
			attrs = append(attrs, map[string]any{
				"key":   k,
				"value": encodeOTLPValue(v),
			})
		}
		if !hasOI && s.Kind != "" {
			attrs = append(attrs, map[string]any{
				"key":   "openinference.span.kind",
				"value": map[string]any{"stringValue": string(s.Kind)},
			})
		}
		statusCode := 1 // STATUS_CODE_OK
		if s.Status == "error" {
			statusCode = 2 // STATUS_CODE_ERROR
		}
		sp := map[string]any{
			"traceId":           s.TraceID,
			"spanId":            s.SpanID,
			"name":              s.Name,
			"kind":              1, // SPAN_KIND_INTERNAL
			"startTimeUnixNano": strconv.FormatInt(s.StartedAt.UTC().UnixNano(), 10),
			"endTimeUnixNano":   strconv.FormatInt(s.EndedAt.UTC().UnixNano(), 10),
			"attributes":        attrs,
			"status":            map[string]any{"code": statusCode},
		}
		if s.ParentSpanID != "" {
			sp["parentSpanId"] = s.ParentSpanID
		}
		otlpSpans = append(otlpSpans, sp)
	}

	req := map[string]any{
		"resourceSpans": []map[string]any{
			{
				"resource": map[string]any{
					"attributes": []map[string]any{
						{"key": "service.name", "value": map[string]any{"stringValue": serviceName}},
					},
				},
				"scopeSpans": []map[string]any{
					{
						"scope": map[string]any{"name": "aegis.canonical_trace", "version": "1.0"},
						"spans": otlpSpans,
					},
				},
			},
		},
	}
	return json.Marshal(req)
}

func encodeOTLPValue(v any) map[string]any {
	switch x := v.(type) {
	case string:
		return map[string]any{"stringValue": x}
	case bool:
		return map[string]any{"boolValue": x}
	case int:
		return map[string]any{"intValue": strconv.Itoa(x)}
	case int64:
		return map[string]any{"intValue": strconv.FormatInt(x, 10)}
	case float64:
		return map[string]any{"doubleValue": x}
	default:
		return map[string]any{"stringValue": fmt.Sprint(x)}
	}
}

// OTLPExporter sends canonical GenAI span batches over OTLP/HTTP JSON.
type OTLPExporter struct {
	cfg    OTLPConfig
	client *http.Client
}

func NewOTLPExporter(cfg OTLPConfig, client *http.Client) *OTLPExporter {
	if cfg.Timeout <= 0 {
		cfg.Timeout = 10 * time.Second
	}
	if client == nil {
		client = &http.Client{Timeout: cfg.Timeout}
	}
	return &OTLPExporter{cfg: cfg, client: client}
}

// ExportSpans posts spans to the configured OTLP endpoint and returns the
// DF-21 DeliveryStatus (`acked`, `failed`, or `uncertain` on timeout).
func (e *OTLPExporter) ExportSpans(ctx context.Context, spans []CanonicalSpan) (DeliveryStatus, error) {
	if len(spans) == 0 {
		return DeliveryAcked, nil
	}
	if !e.cfg.Enabled() {
		return DeliveryFailed, errors.New("otlp endpoint not configured")
	}
	payload, err := BuildOTLPPayload(e.cfg.ServiceName, spans)
	if err != nil {
		return DeliveryFailed, err
	}
	reqCtx, cancel := context.WithTimeout(ctx, e.cfg.Timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, e.cfg.Endpoint, bytes.NewReader(payload))
	if err != nil {
		return DeliveryFailed, err
	}
	req.Header.Set("Content-Type", "application/json")
	if e.cfg.AuthHeader != "" {
		req.Header.Set("Authorization", e.cfg.AuthHeader)
	}
	resp, err := e.client.Do(req)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) || os.IsTimeout(err) {
			return DeliveryUncertain, err
		}
		return DeliveryFailed, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return DeliveryAcked, nil
	}
	return DeliveryFailed, fmt.Errorf("otlp collector returned HTTP %d", resp.StatusCode)
}
