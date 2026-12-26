package chaos

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/idempotency"
	"github.com/aegis/aegis/internal/knowledge"
	"github.com/aegis/aegis/internal/queue"
	"github.com/aegis/aegis/internal/router"
	"github.com/aegis/aegis/internal/stream"
	"github.com/gofiber/fiber/v3"
)

type enqueueRecorder struct {
	mu    sync.Mutex
	tasks []queue.DispatchTask
}

func (r *enqueueRecorder) Enqueue(_ context.Context, t queue.DispatchTask) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.tasks = append(r.tasks, t)
	return t.RunID, nil
}

type boom struct{}

func (boom) Retrieve(context.Context, knowledge.RetrieveQuery) ([]knowledge.Snippet, error) {
	return nil, errors.New("knowledge down")
}
func (boom) Ingest(context.Context, knowledge.Record) error { return nil }
func (boom) Health(context.Context) knowledge.Health        { return knowledge.Health{} }

func TestKnowledgeDownStillAccepted(t *testing.T) {
	idp := auth.NewMockProvider([]byte("test-secret-key-32-bytes-long!!"), "test-issuer", "aegis-test")
	tok, err := idp.Issue(auth.Principal{
		ID:         "usr_test",
		Kind:       auth.KindHuman,
		Workspaces: []string{"ws_x"},
	})
	if err != nil {
		t.Fatal(err)
	}
	rec := &enqueueRecorder{}
	app := fiber.New()
	router.RegisterRoutes(app, router.NewAPIGroup(app, idp, audit.NoopLedger{}), stream.NewHub(), rec, idempotency.NewInMemoryStore(24*time.Hour), idp, audit.NoopLedger{}, nil, boom{}, nil, nil, nil)

	body, _ := json.Marshal(map[string]any{
		"workspace_id": "ws_x",
		"principal_id": "usr_test",
		"prompt":       "hello",
		"idempotency_key": "k1",
	})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/runs", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("status %d want 202 body %s", resp.StatusCode, raw)
	}
	if len(rec.tasks) != 1 {
		t.Fatalf("enqueued %d", len(rec.tasks))
	}
	if _, ok := rec.tasks[0].Context["grounding"]; ok {
		t.Fatalf("grounding present on failure: %+v", rec.tasks[0].Context)
	}
}
