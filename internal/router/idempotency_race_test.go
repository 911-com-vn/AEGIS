// internal/router/idempotency_race_test.go
//
// Regression guard for the TOCTOU window in POST /api/v1/runs.
//
// The handler checks idempotency with idem.Get (line ~67) and records it much
// later with idem.Put (line ~82) as TWO SEPARATE calls. Two concurrent requests
// carrying the same Idempotency-Key therefore both MISS the check, both mint a
// run_id, and both enqueue: the key that exists precisely to prevent duplicate
// work produces two runs.
//
// The store is not at fault — InMemoryStore.Put is mutex-guarded and returns the
// EXISTING run_id for an unexpired key (internal/idempotency/store.go:44). The
// defects are in the handler:
//
//	(a) check-and-reserve is not atomic, and
//	(b) Put's return value is DISCARDED (`_, err := idem.Put(...)`), so the
//	    loser of the race never learns it lost.
package router

import (
	"context"
	"fmt"
	"io"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/idempotency"
	"github.com/aegis/aegis/internal/queue"
	"github.com/gofiber/fiber/v3"
)

const raceTestKey = "test-secret-key-32-bytes-long!!"

// countingEnqueuer records every dispatch the handler performs.
type countingEnqueuer struct {
	mu    sync.Mutex
	calls []queue.DispatchTask
	hold  time.Duration
}

func (e *countingEnqueuer) Enqueue(_ context.Context, t queue.DispatchTask) (string, error) {
	if e.hold > 0 {
		time.Sleep(e.hold)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.calls = append(e.calls, t)
	return "job_1", nil
}

func (e *countingEnqueuer) count() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return len(e.calls)
}

func (e *countingEnqueuer) runIDs() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]string, 0, len(e.calls))
	for _, c := range e.calls {
		out = append(out, c.RunID)
	}
	return out
}

func raceTestToken(t *testing.T, idp *auth.MockProvider) string {
	t.Helper()
	tok, err := idp.Issue(auth.Principal{
		ID:         "usr_race",
		Kind:       auth.KindHuman,
		Workspaces: []string{"ws_race"},
		ExpiresAt:  time.Now().Add(time.Hour),
	})
	if err != nil {
		t.Fatalf("issue token: %v", err)
	}
	return tok
}

// TestPostRunsConcurrentSameIdempotencyKeyDispatchesOnce fires N identical
// requests through a barrier and asserts that the idempotency key produced
// EXACTLY ONE dispatch.
func TestPostRunsConcurrentSameIdempotencyKeyDispatchesOnce(t *testing.T) {
	const (
		concurrency = 64
		rounds      = 10
		key         = "idem-race-key"
	)

	idp := auth.NewMockProvider([]byte(raceTestKey), "test-issuer", "aegis-test")
	token := raceTestToken(t, idp)

	duplicates := 0
	for round := 0; round < rounds; round++ {
		enq := &countingEnqueuer{}
		app := fiber.New()
		RegisterRoutes(app, NewAPIGroup(app, idp, audit.NoopLedger{}), nil, enq,
			idempotency.NewInMemoryStore(10*time.Minute), idp, audit.NoopLedger{}, nil, nil, nil, nil, nil)

		body := fmt.Sprintf(
			`{"workspace_id":"ws_race","principal_id":"usr_race","prompt":"do the thing","idempotency_key":%q}`, key)

		start := make(chan struct{})
		var wg sync.WaitGroup
		for i := 0; i < concurrency; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				req := httptest.NewRequest("POST", "/api/v1/runs", strings.NewReader(body))
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("Authorization", "Bearer "+token)
				resp, err := app.Test(req)
				if err != nil {
					return
				}
				_, _ = io.Copy(io.Discard, resp.Body)
				_ = resp.Body.Close()
			}()
		}
		close(start)
		wg.Wait()

		if got := enq.count(); got != 1 {
			duplicates++
			t.Logf("round %d: %d dispatches for ONE idempotency key (run_ids=%v)",
				round, got, enq.runIDs())
		}
	}

	if duplicates > 0 {
		t.Errorf("idempotency violated in %d/%d rounds: concurrent requests with the "+
			"same Idempotency-Key dispatched more than once — check-and-reserve must be "+
			"atomic and Put's return value must be honoured", duplicates, rounds)
	}
}
