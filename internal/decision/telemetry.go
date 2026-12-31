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

const (
	// maxTrackedEvaluators bounds the distinct keys stored in Client.byEval so
	// caller-supplied evaluator names cannot grow memory or metric cardinality
	// without limit.
	maxTrackedEvaluators = 64
	// overflowEvaluatorName aggregates evaluator names first seen after the cap.
	overflowEvaluatorName = "other"
)

func normalizeEvaluatorName(name string) string {
	// Fast path: already-normalized ASCII names are returned as-is, so the two
	// calls per evaluation (getEvalCounters + emitObserver) do not allocate.
	if isNormalizedASCII(name) {
		return name
	}
	n := strings.TrimSpace(strings.ToLower(name))
	if n == "" {
		return "generic"
	}
	return n
}

// isNormalizedASCII reports whether name is non-empty, pure ASCII, has no
// leading/trailing ASCII whitespace and no uppercase ASCII letters, i.e. it is
// already equal to strings.TrimSpace(strings.ToLower(name)). Non-ASCII names
// take the slow path so Unicode casing and whitespace keep their old behavior.
func isNormalizedASCII(name string) bool {
	if name == "" || isASCIISpace(name[0]) || isASCIISpace(name[len(name)-1]) {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		if c >= 0x80 || ('A' <= c && c <= 'Z') {
			return false
		}
	}
	return true
}

func isASCIISpace(c byte) bool {
	switch c {
	case ' ', '\t', '\n', '\v', '\f', '\r':
		return true
	}
	return false
}

func (c *Client) getEvalCounters(evaluator string) *evalCounters {
	name := normalizeEvaluatorName(evaluator)
	if v, ok := c.byEval.Load(name); ok {
		return v.(*evalCounters)
	}
	nc := &evalCounters{}
	if name != overflowEvaluatorName {
		// Reserve a slot before inserting so concurrent callers can never
		// push the map past maxTrackedEvaluators distinct keys.
		for {
			n := c.trackedEvaluators.Load()
			if n >= maxTrackedEvaluators {
				name = overflowEvaluatorName
				break
			}
			if c.trackedEvaluators.CompareAndSwap(n, n+1) {
				break
			}
		}
	}
	actual, loaded := c.byEval.LoadOrStore(name, nc)
	if loaded && name != overflowEvaluatorName {
		// Another goroutine stored the same name first; release the slot.
		c.trackedEvaluators.Add(-1)
	}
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
