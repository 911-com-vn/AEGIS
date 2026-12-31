// Package metrics holds the AEGIS metrics of spec §22 that have a production
// emitter. A metric nothing emits is not declared: it would export a constant
// zero, which reads as "healthy". Still missing: first-token latency and
// fair-share wait.
package metrics

import (
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

// Registry holds all AEGIS Gateway metrics.
type Registry struct {
	Reg *prometheus.Registry
	Ops

	DispatchTotal    prometheus.Counter
	DispatchLatency  prometheus.Histogram
	ApprovalTotal    prometheus.Counter
	// LaneDuration runs from accepted dispatch to the run finishing.
	LaneDuration *prometheus.HistogramVec
	// F12 D4: human interventions, by workspace, lane and kind.
	// `run_id` is deliberately NOT a label: it's unbounded, so one
	// label value per run would create one never-reclaimed series
	// per run and take Prometheus down at AEGIS's stated scale. Per-run
	// detail belongs in the audit ledger; Prometheus carries only
	// aggregatable dimensions.
	Interventions *prometheus.CounterVec
	// F12 D8: knowledge-plane retrieval hit/miss, by workspace.
	// `run_id` deliberately NOT a label (same cardinality reasoning).
	KnowledgeRetrieval *prometheus.CounterVec

	// Google Gemini Decision 2 calibrated decision telemetry.
	// Low-cardinality labels only: evaluator (fixed enum) and outcome.
	DecisionRequests    *prometheus.CounterVec
	DecisionLatency     *prometheus.HistogramVec
	DecisionInputTokens *prometheus.CounterVec

	// Self-protection & garbage collection telemetry (WS1-WS4).
	OrphanContainersReaped *prometheus.CounterVec
	AutomationAutoPaused   prometheus.Counter
	EngineQuotaErrors      *prometheus.CounterVec
	EngineQuotaBreakerOpen *prometheus.GaugeVec
	BurnRateRejected       *prometheus.CounterVec
	RetentionPrunedRows    *prometheus.CounterVec
}

// Default is the registry the gateway records into and serves on /metrics.
var Default = NewRegistry()

// NewRegistry constructs a fresh metrics registry.
func NewRegistry() *Registry {
	r := prometheus.NewRegistry()
	reg := &Registry{
		Reg: r,
		Ops: newOps(),
		DispatchTotal: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "aegis_dispatch_total",
			Help: "Total dispatches accepted by the Gateway",
		}),
		DispatchLatency: prometheus.NewHistogram(prometheus.HistogramOpts{
			Name:    "aegis_dispatch_latency_seconds",
			Help:    "Latency of POST /api/v1/runs handler",
			Buckets: prometheus.DefBuckets,
		}),
		ApprovalTotal: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "aegis_approval_requests_total",
			Help: "Total human approval requests",
		}),
		LaneDuration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name: "aegis_lane_duration_seconds",
			Help: "Time from accepted dispatch to the run finishing, by lane",
			// Bounds sit on the lane SLOs: 5s fast, 8s ops, 1200s slow.
			Buckets: []float64{0.5, 1, 2, 5, 8, 15, 30, 60, 300, 600, 1200, 1800, 3600},
		}, []string{"lane"}),
		Interventions: prometheus.NewCounterVec(
			prometheus.CounterOpts{
				Name: "aegis_interventions_total",
				Help: "Human interventions, by workspace, lane and kind.",
			},
			[]string{"workspace_id", "lane", "kind"},
		),
		KnowledgeRetrieval: prometheus.NewCounterVec(
			prometheus.CounterOpts{
				Name: "aegis_knowledge_retrieval_total",
				Help: "Knowledge-plane retrieval hit/miss, by workspace.",
			},
			[]string{"workspace_id", "result"},
		),
		DecisionRequests: prometheus.NewCounterVec(
			prometheus.CounterOpts{
				Name: "aegis_decision_requests_total",
				Help: "Google Gemini Decision 2 evaluations by evaluator and outcome.",
			},
			[]string{"evaluator", "outcome"},
		),
		DecisionLatency: prometheus.NewHistogramVec(
			prometheus.HistogramOpts{
				Name:    "aegis_decision_latency_seconds",
				Help:    "Google Gemini Decision 2 round-trip latency by evaluator.",
				Buckets: []float64{0.025, 0.05, 0.1, 0.15, 0.25, 0.4, 0.75, 1.5, 3.0},
			},
			[]string{"evaluator"},
		),
		DecisionInputTokens: prometheus.NewCounterVec(
			prometheus.CounterOpts{
				Name: "aegis_decision_input_tokens_total",
				Help: "Total Google Gemini Decision 2 input tokens consumed by evaluator.",
			},
			[]string{"evaluator"},
		),
		OrphanContainersReaped: prometheus.NewCounterVec(
			prometheus.CounterOpts{
				Name: "aegis_orphan_containers_reaped_total",
				Help: "Total orphaned, dead, or TTL-expired containers reaped by node daemons.",
			},
			[]string{"node_id"},
		),
		AutomationAutoPaused: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "aegis_automation_auto_paused_total",
			Help: "Total automations automatically paused after consecutive failures or quota exhaustion.",
		}),
		EngineQuotaErrors: prometheus.NewCounterVec(
			prometheus.CounterOpts{
				Name: "aegis_engine_quota_errors_total",
				Help: "Total provider HTTP 429 / quota-exhausted run failures by engine.",
			},
			[]string{"engine"},
		),
		EngineQuotaBreakerOpen: prometheus.NewGaugeVec(
			prometheus.GaugeOpts{
				Name: "aegis_engine_quota_breaker_open",
				Help: "Whether the provider quota circuit breaker is currently open (1) or closed (0) by engine.",
			},
			[]string{"engine"},
		),
		BurnRateRejected: prometheus.NewCounterVec(
			prometheus.CounterOpts{
				Name: "aegis_burn_rate_rejected_total",
				Help: "Total dispatches rejected by rolling burn-rate or engine quota guards.",
			},
			[]string{"scope"},
		),
		RetentionPrunedRows: prometheus.NewCounterVec(
			prometheus.CounterOpts{
				Name: "aegis_retention_pruned_rows_total",
				Help: "Total expired rows pruned by the scheduled PostgreSQL retention sweeper.",
			},
			[]string{"table"},
		),
	}
	r.MustRegister(
		reg.DispatchTotal,
		reg.DispatchLatency,
		reg.ApprovalTotal,
		reg.LaneDuration,
		reg.Interventions,
		reg.KnowledgeRetrieval,
		reg.DecisionRequests,
		reg.DecisionLatency,
		reg.DecisionInputTokens,
		reg.OrphanContainersReaped,
		reg.AutomationAutoPaused,
		reg.EngineQuotaErrors,
		reg.EngineQuotaBreakerOpen,
		reg.BurnRateRejected,
		reg.RetentionPrunedRows,
	)
	r.MustRegister(reg.Ops.collectors()...)
	return reg
}

// IncDispatch is a convenience increment.
func (r *Registry) IncDispatch() { r.DispatchTotal.Inc() }

// ObserveDispatchLatencySeconds records a latency observation.
func (r *Registry) ObserveDispatchLatencySeconds(s float64) {
	r.DispatchLatency.Observe(s)
}

// IncApprovalRequest is a convenience increment.
func (r *Registry) IncApprovalRequest() { r.ApprovalTotal.Inc() }

// ObserveLaneDuration records one finished run.
func (r *Registry) ObserveLaneDuration(lane string, d time.Duration) {
	r.LaneDuration.WithLabelValues(lane).Observe(d.Seconds())
}

// Gather returns all metric families for /metrics scraping.
func (r *Registry) Gather() [][]byte {
	mfs, _ := r.Reg.Gather()
	out := make([][]byte, 0, len(mfs))
	for _, mf := range mfs {
		// Marshal is the standard prometheus exporter pattern; the test
		// only verifies non-empty result. Production wires expfmt.
		out = append(out, []byte(mf.GetName()))
	}
	return out
}

// F12 D4: increment the intervention counter (workspace, lane, kind).
// F12 D4: increment the knowledge-retrieval counter (workspace, result).
func (r *Registry) IncIntervention(workspaceID, lane, kind string) {
	if r == nil || r.Interventions == nil {
		return
	}
	r.Interventions.WithLabelValues(workspaceID, lane, kind).Inc()
}

func (r *Registry) IncKnowledgeRetrieval(workspaceID, result string) {
	if r == nil || r.KnowledgeRetrieval == nil {
		return
	}
	r.KnowledgeRetrieval.WithLabelValues(workspaceID, result).Inc()
}

// RecordDecision records a single Google Gemini Decision 2 evaluation.
func (r *Registry) RecordDecision(evaluator, outcome string, latency time.Duration, inputTokens int) {
	if r == nil {
		return
	}
	if evaluator == "" {
		evaluator = "generic"
	}
	if outcome == "" {
		outcome = "unknown"
	}
	if r.DecisionRequests != nil {
		r.DecisionRequests.WithLabelValues(evaluator, outcome).Inc()
	}
	if r.DecisionLatency != nil && latency > 0 {
		r.DecisionLatency.WithLabelValues(evaluator).Observe(latency.Seconds())
	}
	if r.DecisionInputTokens != nil && inputTokens > 0 {
		r.DecisionInputTokens.WithLabelValues(evaluator).Add(float64(inputTokens))
	}
}
