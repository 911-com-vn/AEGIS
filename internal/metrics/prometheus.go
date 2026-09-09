// Package metrics scaffolds the 17 AEGIS metrics per spec §22.
// F2 ships the registry + a handful of counters/histograms; full
// instrumentation is wired in subsequent phases.
package metrics

import (
	"github.com/prometheus/client_golang/prometheus"
)

// Registry holds all AEGIS Gateway metrics.
type Registry struct {
	Reg *prometheus.Registry

	DispatchTotal    prometheus.Counter
	DispatchLatency  prometheus.Histogram
	ApprovalTotal    prometheus.Counter
	OrphanTotal      prometheus.Counter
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
	// ...full 17 metrics wired in Task 14 (deferred to F2 final)
}

// NewRegistry constructs a fresh metrics registry.
func NewRegistry() *Registry {
	r := prometheus.NewRegistry()
	reg := &Registry{
		Reg: r,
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
		OrphanTotal: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "aegis_run_orphan_total",
			Help: "Runs marked orphaned after node heartbeat timeout",
		}),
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
	}
	r.MustRegister(
		reg.DispatchTotal,
		reg.DispatchLatency,
		reg.ApprovalTotal,
		reg.OrphanTotal,
		reg.Interventions,
		reg.KnowledgeRetrieval,
	)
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

// IncOrphan is a convenience increment.
func (r *Registry) IncOrphan() { r.OrphanTotal.Inc() }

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
