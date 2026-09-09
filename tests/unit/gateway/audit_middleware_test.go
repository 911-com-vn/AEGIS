package gateway

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/auth"
	"github.com/gofiber/fiber/v3"
)

// recordingLedger captures Append calls in-memory. A mutex protects the
// events slice against the async goroutine in RecordMiddleware; tests
// call wait() to block until any in-flight Append has landed.
type recordingLedger struct {
	mu     sync.Mutex
	events []audit.Event
	done   chan struct{}
}

func newRecordingLedger() *recordingLedger {
	return &recordingLedger{done: make(chan struct{}, 16)}
}

func (r *recordingLedger) Append(_ context.Context, ev audit.Event) (int64, error) {
	r.mu.Lock()
	r.events = append(r.events, ev)
	n := int64(len(r.events))
	r.mu.Unlock()
	r.done <- struct{}{}
	return n, nil
}
func (r *recordingLedger) Replay(_ context.Context, _ int64, _ int) ([]audit.Event, error) { return nil, nil }
func (r *recordingLedger) ReplayChain(_ context.Context, _ int64, _ int) ([]audit.ChainRow, error) { return nil, nil }
func (r *recordingLedger) Close() error { return nil }

// wait blocks until at least n events have been recorded.
func (r *recordingLedger) wait(t *testing.T, n int) {
	t.Helper()
	for i := 0; i < n; i++ {
		<-r.done
	}
}

func TestAuditMiddlewareRecords(t *testing.T) {
	rec := newRecordingLedger()
	mp := auth.NewMockProvider([]byte("test-secret-key-32-bytes-long!!"), "test-iss", "aegis-test")
	p := auth.Principal{ID: "usr_a", Kind: auth.KindHuman, Workspaces: []string{"ws_a"}, Groups: []string{"grp_a"}}
	tok, _ := mp.Issue(p)

	app := fiber.New()
	// RecordMiddleware only reads the principal; auth.RequireBearer must run
	// first so the principal lands in the request context.
	auth.RequireBearer(app, mp, nil)
	audit.RecordMiddleware(app, rec)
	app.Get("/workspaces/:ws_id/data", func(c fiber.Ctx) error {
		return c.SendString("ok")
	})
	req := httptest.NewRequest(http.MethodGet, "/workspaces/ws_a/data", nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, _ := app.Test(req)
	defer resp.Body.Close()
	rec.wait(t, 1)
	rec.mu.Lock()
	defer rec.mu.Unlock()
	if len(rec.events) != 1 {
		t.Fatalf("expected 1 event, got %d", len(rec.events))
	}
	if rec.events[0].Action != "GET /workspaces/:ws_id/data" {
		t.Errorf("action: got %q", rec.events[0].Action)
	}
	if rec.events[0].PrincipalID != "usr_a" {
		t.Errorf("principal_id: got %q", rec.events[0].PrincipalID)
	}
	if rec.events[0].WorkspaceID != "ws_a" {
		t.Errorf("workspace_id: got %q", rec.events[0].WorkspaceID)
	}
	if len(rec.events[0].AuthorityChain) == 0 {
		t.Error("authority_chain must be non-empty")
	}
}
