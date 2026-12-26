package knowledge

import (
	"context"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/aegis/aegis/internal/redact"
)

type Guarded struct {
	inner Provider
	now   func() time.Time

	mu          sync.Mutex
	failures    int
	openedAt    time.Time
	circuitOpen bool

	// F12 D8: per-process accumulator of retrieval quality
	// (hits, misses, top score, succeeded). Read by the F12 capture
	// gate (D1) and exported via TotalGap() so tests can assert without
	// coupling to the Guarded mutex.
	hits      int
	misses    int
	topScore  float64
	succeeded int // 1 = yes, 0 = no
}

func NewGuarded(inner Provider, now func() time.Time) *Guarded {
	if inner == nil {
		inner = Noop{}
	}
	if now == nil {
		now = time.Now
	}
	return &Guarded{inner: inner, now: now}
}

func knowledgeOff() bool {
	return strings.EqualFold(strings.TrimSpace(os.Getenv("AEGIS_KNOWLEDGE")), "off")
}

func (g *Guarded) Retrieve(ctx context.Context, q RetrieveQuery) ([]Snippet, error) {
	if knowledgeOff() {
		return nil, nil
	}
	if g.blocked() {
		return nil, nil
	}
	deadline := q.Deadline
	if deadline <= 0 {
		deadline = 150 * time.Millisecond
	}
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, deadline)
	defer cancel()

	type outcome struct {
		snips []Snippet
		err   error
		panic any
	}
	ch := make(chan outcome, 1)
	go func() {
		defer func() {
			if rec := recover(); rec != nil {
				ch <- outcome{panic: rec}
			}
		}()
		s, e := g.inner.Retrieve(ctx, q)
		ch <- outcome{snips: s, err: e}
	}()

	select {
	case out := <-ch:
		// F12 D8: record a gap signal so the capture gate (D1) can
		// use it. Best-effort: never affects the return value, latency,
		// or circuit-breaker accounting.
		g.recordGap(out.snips, out.err, out.panic, ctx.Err())
		if out.panic != nil || out.err != nil || ctx.Err() != nil {
			g.record(false)
			return nil, nil
		}
		g.record(true)
		return redactSnippets(out.snips), nil
	case <-ctx.Done():
		g.recordGap(nil, nil, nil, ctx.Err())
		g.record(false)
		return nil, nil
	}
}

// redactSnippets covers records stored before a pattern existed, or written
// past the ingest check: the write path alone cannot fix those.
func redactSnippets(in []Snippet) []Snippet {
	out := make([]Snippet, len(in))
	for i, s := range in {
		s.Text, _ = redact.Redact(s.Text)
		s.Source, _ = redact.Redact(s.Source)
		out[i] = s
	}
	return out
}

// recordGap updates the F12 D8 GapSignal counters. Best-effort: a
// panic in the supplier goroutine, a context timeout, a transport
// error, or a happy result with no hits are all "valid" gap signals.
func (g *Guarded) recordGap(snips []Snippet, err error, panicv any, ctxErr error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if panicv != nil || err != nil || ctxErr != nil {
		g.misses++
		return
	}
	if len(snips) == 0 {
		g.misses++
		return
	}
	g.hits++
	if top, ok := topScoreOf(snips); ok && top > g.topScore {
		g.topScore = top
	}
}

// topScoreOf returns the largest Confidence across the snippets.
// Confidence is the per-snippet score set by the embedder (Cosine for
// pgvector; deterministic hash for the F12 release's mock embedder).
func topScoreOf(s []Snippet) (float64, bool) {
	var top float64
	var have bool
	for _, x := range s {
		if x.Confidence > top {
			top = x.Confidence
		}
		have = true
	}
	return top, have
}

// GapSignal returns the F12 D8 accumulator as a snapshot copy. The
// capture gate (D1) calls this to drive ShouldCapture.
func (g *Guarded) GapSignal() GapSignal {
	g.mu.Lock()
	defer g.mu.Unlock()
	return GapSignal{
		Hits:      g.hits,
		Misses:    g.misses,
		TopScore:  g.topScore,
		Succeeded: g.succeeded > 0,
	}
}

func (g *Guarded) Ingest(ctx context.Context, rec Record) (err error) {
	defer func() {
		if rec := recover(); rec != nil {
			err = fmt.Errorf("ingest panic: %v", rec)
		}
	}()
	return g.inner.Ingest(ctx, rec)
}

func (g *Guarded) Health(ctx context.Context) Health {
	if knowledgeOff() {
		return Health{OK: true, LatencyP95Ms: 0}
	}
	return g.inner.Health(ctx)
}

func (g *Guarded) blocked() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.circuitOpen {
		return false
	}
	if g.now().Sub(g.openedAt) >= 60*time.Second {
		return false // half-open: allow one inner call
	}
	return true
}

func (g *Guarded) record(ok bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if ok {
		g.failures = 0
		g.circuitOpen = false
		return
	}
	if g.circuitOpen && g.now().Sub(g.openedAt) < 60*time.Second {
		return // failures while open do not extend the window
	}
	g.failures++
	if g.failures >= 5 {
		g.circuitOpen = true
		g.openedAt = g.now()
	}
}

var _ Provider = (*Guarded)(nil)
