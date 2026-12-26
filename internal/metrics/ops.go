package metrics

import (
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

// Ops holds the metrics behind the operational alerts in
// deploy/prometheus/alerts.yaml.
type Ops struct {
	// RunsFinished counts runs by how they ended: completed, failed or
	// orphaned (their node was lost). Cancelled runs are not counted.
	RunsFinished *prometheus.CounterVec
	// PromptTokens counts input tokens by kind: cache_read, cache_write or
	// uncached. Only engines that report their cache use are included.
	PromptTokens *prometheus.CounterVec
	// BudgetConsumed is the share of a workspace's pool spent this period.
	BudgetConsumed *prometheus.GaugeVec
	// AuditLastAttempt and AuditLastEvent are zero without an audit ledger. A
	// ledger that fails lets the attempt run ahead of the last written event; an
	// idle gateway leaves both where they are.
	AuditLastAttempt prometheus.Gauge
	AuditLastEvent   prometheus.Gauge
}

func newOps() Ops {
	o := Ops{
		RunsFinished: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "aegis_runs_finished_total",
			Help: "Runs by outcome: completed, failed or orphaned.",
		}, []string{"status"}),
		PromptTokens: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "aegis_prompt_tokens_total",
			Help: "Input tokens by kind: cache_read, cache_write or uncached.",
		}, []string{"kind"}),
		BudgetConsumed: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: "aegis_dept_budget_consumed_ratio",
			Help: "Share of the shared spend pool used in the current period.",
		}, []string{"workspace_id", "dept"}),
		AuditLastAttempt: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "aegis_audit_last_attempt_timestamp_seconds",
			Help: "When the gateway last tried to write an audit event.",
		}),
		AuditLastEvent: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "aegis_audit_last_event_timestamp_seconds",
			Help: "When an audit event was last written.",
		}),
	}
	// A counter that first appears at 1 hides its first increase from rate().
	for _, s := range []string{"completed", "failed", "orphaned"} {
		o.RunsFinished.WithLabelValues(s)
	}
	for _, k := range []string{"cache_read", "cache_write", "uncached"} {
		o.PromptTokens.WithLabelValues(k)
	}
	return o
}

func (o Ops) collectors() []prometheus.Collector {
	return []prometheus.Collector{o.RunsFinished, o.PromptTokens, o.BudgetConsumed, o.AuditLastAttempt, o.AuditLastEvent}
}

// maxTokensPerReport bounds one report. The numbers come from a node, and a
// counter cannot be corrected afterwards.
const maxTokensPerReport = 1e9

// AddPromptTokens records the input tokens of one finished agent call. A report
// with an impossible value is ignored.
func (o Ops) AddPromptTokens(uncached, cacheRead, cacheWrite float64) {
	for _, n := range []float64{uncached, cacheRead, cacheWrite} {
		if !(n >= 0 && n <= maxTokensPerReport) {
			return
		}
	}
	o.PromptTokens.WithLabelValues("uncached").Add(uncached)
	o.PromptTokens.WithLabelValues("cache_read").Add(cacheRead)
	o.PromptTokens.WithLabelValues("cache_write").Add(cacheWrite)
}

// SetUnix sets a timestamp gauge.
func SetUnix(g prometheus.Gauge, t time.Time) { g.Set(float64(t.UnixMilli()) / 1000) }
