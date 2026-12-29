package router

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/aegis/aegis/internal/auth"
	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestKnowledgeDocumentsReingestIntegration(t *testing.T) {
	dsn := os.Getenv("AEGIS_TEST_PG_DSN")
	if dsn == "" {
		t.Skip("AEGIS_TEST_PG_DSN not set")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("connect pg: %v", err)
	}
	defer pool.Close()

	p := auth.Principal{ID: "usr_kb_test", Kind: auth.KindHuman, Workspaces: []string{"ws_kb_reingest"}}
	app := fiber.New()
	app.Use(func(c fiber.Ctx) error {
		c.Locals("auth.principal", p)
		return c.Next()
	})
	RegisterKnowledgeRoutes(app.Group("/api/v1"), pool)

	payload := map[string]any{
		"workspace_id": "ws_kb_reingest",
		"vault":        "wiki",
		"title":        "Initial Title",
		"source":       "doc.md",
		"chunk_mode":   "parent_child",
		"content":      "# Heading One\n\nParagraph alpha content.\n\n## Sub\n\nParagraph beta content.",
		"metadata":     map[string]any{"ver": 1},
	}
	raw1, _ := json.Marshal(payload)
	req1 := httptest.NewRequest(http.MethodPost, "/api/v1/knowledge/documents", bytes.NewReader(raw1))
	req1.Header.Set("Content-Type", "application/json")
	resp1, err := app.Test(req1)
	if err != nil || resp1.StatusCode != http.StatusCreated {
		var b bytes.Buffer
		if resp1 != nil && resp1.Body != nil {
			_, _ = b.ReadFrom(resp1.Body)
		}
		t.Fatalf("first ingest: status=%d body=%s err=%v", resp1.StatusCode, b.String(), err)
	}
	var out1 struct {
		DocID         string `json:"doc_id"`
		AuthzRevision int64  `json:"authz_revision"`
		Reingested    bool   `json:"reingested"`
		ChunkCount    int    `json:"chunk_count"`
	}
	if err := json.NewDecoder(resp1.Body).Decode(&out1); err != nil {
		t.Fatalf("decode first response: %v", err)
	}
	if out1.DocID == "" || out1.AuthzRevision != 1 || out1.Reingested || out1.ChunkCount == 0 {
		t.Fatalf("unexpected first ingest response: %+v", out1)
	}
	defer func() {
		_, _ = pool.Exec(ctx, `DELETE FROM knowledge_lifecycle_outbox WHERE workspace_id = 'ws_kb_reingest'`)
		_, _ = pool.Exec(ctx, `DELETE FROM knowledge_documents WHERE workspace_id = 'ws_kb_reingest'`)
	}()

	// Duplicate content re-ingest must reuse the existing doc_id, bump authz_revision,
	// replace chunks atomically, and enqueue a 'reindex' outbox entry instead of 500/23503.
	payload["title"] = "Updated Title"
	payload["metadata"] = map[string]any{"ver": 2}
	raw2, _ := json.Marshal(payload)
	req2 := httptest.NewRequest(http.MethodPost, "/api/v1/knowledge/documents", bytes.NewReader(raw2))
	req2.Header.Set("Content-Type", "application/json")
	resp2, err := app.Test(req2)
	if err != nil || resp2.StatusCode != http.StatusOK {
		t.Fatalf("re-ingest: status=%v err=%v", resp2, err)
	}
	var out2 struct {
		DocID         string `json:"doc_id"`
		AuthzRevision int64  `json:"authz_revision"`
		Reingested    bool   `json:"reingested"`
		ChunkCount    int    `json:"chunk_count"`
	}
	if err := json.NewDecoder(resp2.Body).Decode(&out2); err != nil {
		t.Fatalf("decode second response: %v", err)
	}
	if out2.DocID != out1.DocID || out2.AuthzRevision != 2 || !out2.Reingested || out2.ChunkCount != out1.ChunkCount {
		t.Fatalf("unexpected re-ingest response: first=%+v second=%+v", out1, out2)
	}

	var chunkCount int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM knowledge_chunks WHERE document_id = $1`, out1.DocID).Scan(&chunkCount); err != nil {
		t.Fatalf("count chunks: %v", err)
	}
	if chunkCount != out1.ChunkCount {
		t.Fatalf("expected %d chunks after replace, got %d", out1.ChunkCount, chunkCount)
	}

	var reindexCount int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM knowledge_lifecycle_outbox WHERE document_id = $1 AND op = 'reindex'`, out1.DocID).Scan(&reindexCount); err != nil {
		t.Fatalf("count reindex outbox: %v", err)
	}
	if reindexCount != 1 {
		t.Fatalf("expected 1 reindex outbox entry, got %d", reindexCount)
	}
}
