package decision

import (
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Observer receives low-cardinality telemetry for each Decision 2 evaluation.
// outcome is one of: "ok", "fallback", "sovereign", "disabled", "error".
type Observer func(evaluator, outcome string, latency time.Duration, inputTokens int)

// EvaluatorStats holds atomic telemetry counters for a single evaluator name.
type EvaluatorStats struct {
	Evaluator        string  `json:"evaluator"`
	Requests         int64   `json:"requests"`
	Succeeded        int64   `json:"succeeded"`
	Fallbacks        int64   `json:"fallbacks"`
	SovereignBlocked int64   `json:"sovereign_blocked"`
	InputTokens      int64   `json:"input_tokens"`
	TotalMS          int64   `json:"total_ms"`
	AvgLatencyMS     float64 `json:"avg_latency_ms"`
	EstimatedUSD     float64 `json:"estimated_usd"`
}

type evalCounters struct {
	requests         atomic.Int64
	succeeded        atomic.Int64
	fallbacks        atomic.Int64
	sovereignBlocked atomic.Int64
	inputTokens      atomic.Int64
	totalMS          atomic.Int64
}

func normalizeEvaluatorName(name string) string {
	n := strings.TrimSpace(strings.ToLower(name))
	if n == "" {
		return "generic"
	}
	return n
}

func (c *Client) getEvalCounters(evaluator string) *evalCounters {
	name := normalizeEvaluatorName(evaluator)
	if v, ok := c.byEval.Load(name); ok {
		return v.(*evalCounters)
	}
	nc := &evalCounters{}
	actual, _ := c.byEval.LoadOrStore(name, nc)
	return actual.(*evalCounters)
}

// SetObserver attaches an optional callback (e.g., Prometheus metrics recorder).
// Safe for concurrent use.
func (c *Client) SetObserver(fn Observer) {
	if c == nil {
		return
	}
	c.obsMu.Lock()
	c.observer = fn
	c.obsMu.Unlock()
}

func (c *Client) emitObserver(evaluator, outcome string, latency time.Duration, inputTokens int) {
	if c == nil {
		return
	}
	c.obsMu.RLock()
	fn := c.observer
	c.obsMu.RUnlock()
	if fn != nil {
		fn(normalizeEvaluatorName(evaluator), outcome, latency, inputTokens)
	}
}

func (c *Client) recordEvalFallback(evaluator, outcome string, latency time.Duration) {
	if c == nil {
		return
	}
	c.fallbacks.Add(1)
	ec := c.getEvalCounters(evaluator)
	ec.fallbacks.Add(1)
	if outcome == "sovereign" {
		c.sovereignBlocked.Add(1)
		ec.sovereignBlocked.Add(1)
	}
	c.emitObserver(evaluator, outcome, latency, 0)
}

func (c *Client) recordEvalSuccess(evaluator string, latency time.Duration, inputTokens int) {
	if c == nil {
		return
	}
	latMS := latency.Milliseconds()
	c.succeeded.Add(1)
	c.totalMS.Add(latMS)
	if inputTokens > 0 {
		c.inputTokens.Add(int64(inputTokens))
	}
	ec := c.getEvalCounters(evaluator)
	ec.succeeded.Add(1)
	ec.totalMS.Add(latMS)
	if inputTokens > 0 {
		ec.inputTokens.Add(int64(inputTokens))
	}
	c.emitObserver(evaluator, "ok", latency, inputTokens)
}

// snapshotEvaluators returns a deterministic sorted breakdown per evaluator.
func (c *Client) snapshotEvaluators() []EvaluatorStats {
	out := make([]EvaluatorStats, 0)
	c.byEval.Range(func(k, v any) bool {
		name, _ := k.(string)
		ec, _ := v.(*evalCounters)
		if ec == nil {
			return true
		}
		succ := ec.succeeded.Load()
		totMS := ec.totalMS.Load()
		toks := ec.inputTokens.Load()
		avg := 0.0
		if succ > 0 {
			avg = float64(totMS) / float64(succ)
		}
		out = append(out, EvaluatorStats{
			Evaluator:        name,
			Requests:         ec.requests.Load(),
			Succeeded:        succ,
			Fallbacks:        ec.fallbacks.Load(),
			SovereignBlocked: ec.sovereignBlocked.Load(),
			InputTokens:      toks,
			TotalMS:          totMS,
			AvgLatencyMS:     avg,
			EstimatedUSD:     float64(toks) * geminiDecision2USDPerToken,
		})
		return true
	})
	sort.Slice(out, func(i, j int) bool {
		if out[i].Requests != out[j].Requests {
			return out[i].Requests > out[j].Requests
		}
		return out[i].Evaluator < out[j].Evaluator
	})
	return out
}

// ensure sync import stays used cleanly even if refactored.
var _ sync.RWMutex
