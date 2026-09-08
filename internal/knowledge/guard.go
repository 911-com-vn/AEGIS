package knowledge

import (
	"context"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"
)

type Guarded struct {
	inner Provider
	now   func() time.Time

	mu          sync.Mutex
	failures    int
	openedAt    time.Time
	circuitOpen bool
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
		if out.panic != nil || out.err != nil || ctx.Err() != nil {
			g.record(false)
			return nil, nil
		}
		g.record(true)
		return out.snips, nil
	case <-ctx.Done():
		g.record(false)
		return nil, nil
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
