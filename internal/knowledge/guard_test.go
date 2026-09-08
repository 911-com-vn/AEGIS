package knowledge

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

type stub struct {
	retrieve func(ctx context.Context, q RetrieveQuery) ([]Snippet, error)
	ingest   func(ctx context.Context, rec Record) error
	health   func(ctx context.Context) Health
	calls    atomic.Int32
}

func (s *stub) Retrieve(ctx context.Context, q RetrieveQuery) ([]Snippet, error) {
	s.calls.Add(1)
	if s.retrieve != nil {
		return s.retrieve(ctx, q)
	}
	return nil, nil
}
func (s *stub) Ingest(ctx context.Context, rec Record) error {
	s.calls.Add(1)
	if s.ingest != nil {
		return s.ingest(ctx, rec)
	}
	return nil
}
func (s *stub) Health(ctx context.Context) Health {
	s.calls.Add(1)
	if s.health != nil {
		return s.health(ctx)
	}
	return Health{OK: true}
}

func TestGuardedKillSwitchSkipsInner(t *testing.T) {
	inner := &stub{retrieve: func(context.Context, RetrieveQuery) ([]Snippet, error) {
		t.Fatal("inner must not run")
		return nil, nil
	}}
	g := NewGuarded(inner, nil)
	t.Setenv("AEGIS_KNOWLEDGE", "OFF")
	got, err := g.Retrieve(context.Background(), RetrieveQuery{Query: "q"})
	if err != nil || len(got) != 0 {
		t.Fatalf("got=%v err=%v", got, err)
	}
	if inner.calls.Load() != 0 {
		t.Fatalf("inner calls=%d", inner.calls.Load())
	}
}

func TestGuardedDeadline(t *testing.T) {
	inner := &stub{retrieve: func(ctx context.Context, q RetrieveQuery) ([]Snippet, error) {
		time.Sleep(200 * time.Millisecond)
		return []Snippet{{Text: "late"}}, nil
	}}
	g := NewGuarded(inner, nil)
	t.Setenv("AEGIS_KNOWLEDGE", "")
	start := time.Now()
	got, err := g.Retrieve(context.Background(), RetrieveQuery{
		Query:    "q",
		Deadline: 50 * time.Millisecond,
	})
	elapsed := time.Since(start)
	if err != nil || len(got) != 0 {
		t.Fatalf("got=%v err=%v", got, err)
	}
	if elapsed > 150*time.Millisecond {
		t.Fatalf("deadline not enforced: %s", elapsed)
	}
}

func TestGuardedCircuitOpensAfterFiveFailures(t *testing.T) {
	var now atomic.Int64
	clock := func() time.Time { return time.Unix(now.Load(), 0) }
	inner := &stub{retrieve: func(context.Context, RetrieveQuery) ([]Snippet, error) {
		return nil, errors.New("down")
	}}
	g := NewGuarded(inner, clock)
	t.Setenv("AEGIS_KNOWLEDGE", "")
	for i := 0; i < 5; i++ {
		_, _ = g.Retrieve(context.Background(), RetrieveQuery{Query: "q"})
	}
	if inner.calls.Load() != 5 {
		t.Fatalf("calls after 5=%d", inner.calls.Load())
	}
	_, _ = g.Retrieve(context.Background(), RetrieveQuery{Query: "q"})
	if inner.calls.Load() != 5 {
		t.Fatalf("circuit should skip inner, calls=%d", inner.calls.Load())
	}
	now.Store(61)
	_, _ = g.Retrieve(context.Background(), RetrieveQuery{Query: "q"})
	if inner.calls.Load() != 6 {
		t.Fatalf("half-open should call inner, calls=%d", inner.calls.Load())
	}
}

func TestGuardedPanicReturnsEmpty(t *testing.T) {
	inner := &stub{retrieve: func(context.Context, RetrieveQuery) ([]Snippet, error) {
		panic("boom")
	}}
	g := NewGuarded(inner, nil)
	t.Setenv("AEGIS_KNOWLEDGE", "")
	got, err := g.Retrieve(context.Background(), RetrieveQuery{Query: "q"})
	if err != nil || len(got) != 0 {
		t.Fatalf("got=%v err=%v", got, err)
	}
}

func TestGuardedHealthOffDoesNotCallInner(t *testing.T) {
	inner := &stub{health: func(context.Context) Health {
		t.Fatal("inner health")
		return Health{}
	}}
	g := NewGuarded(inner, nil)
	t.Setenv("AEGIS_KNOWLEDGE", "off")
	h := g.Health(context.Background())
	if !h.OK || h.LatencyP95Ms != 0 {
		t.Fatalf("%+v", h)
	}
}

func TestGuardedIngestStillRunsWhenCircuitOpen(t *testing.T) {
	var now atomic.Int64
	clock := func() time.Time { return time.Unix(now.Load(), 0) }
	inner := &stub{
		retrieve: func(context.Context, RetrieveQuery) ([]Snippet, error) {
			return nil, errors.New("down")
		},
	}
	g := NewGuarded(inner, clock)
	t.Setenv("AEGIS_KNOWLEDGE", "")
	for i := 0; i < 5; i++ {
		_, _ = g.Retrieve(context.Background(), RetrieveQuery{Query: "q"})
	}
	inner.calls.Store(0)
	if err := g.Ingest(context.Background(), Record{Body: "x"}); err != nil {
		t.Fatalf("ingest: %v", err)
	}
	if inner.calls.Load() != 1 {
		t.Fatalf("ingest calls=%d", inner.calls.Load())
	}
}

func TestGuardedNilInnerIsNoop(t *testing.T) {
	g := NewGuarded(nil, nil)
	t.Setenv("AEGIS_KNOWLEDGE", "")
	got, err := g.Retrieve(context.Background(), RetrieveQuery{Query: "q"})
	if err != nil || len(got) != 0 {
		t.Fatalf("got=%v err=%v", got, err)
	}
}
