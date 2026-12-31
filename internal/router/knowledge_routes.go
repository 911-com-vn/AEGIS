package router

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/authz"
	"github.com/aegis/aegis/internal/knowledge"
	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// KnowledgeRecordItem is the read-only browser view of knowledge_records (F10).
type KnowledgeRecordItem struct {
	ID          int64     `json:"id"`
	WorkspaceID string    `json:"workspace_id"`
	Vault       string    `json:"vault"`
	Body        string    `json:"body"`
	Source      string    `json:"source,omitempty"`
	Confidence  float64   `json:"confidence"`
	TokenCount  int       `json:"token_count"`
	CreatedAt   time.Time `json:"created_at"`
}

func kbRandID(prefix string) string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return fmt.Sprintf("%s_%d_%s", prefix, time.Now().UTC().UnixNano(), hex.EncodeToString(b[:]))
}

func kbCapabilitySecret() []byte {
	if s := strings.TrimSpace(os.Getenv("AEGIS_KNOWLEDGE_CAP_SECRET")); s != "" {
		return []byte(s)
	}
	// Ephemeral per-process fallback when not explicitly configured.
	var b [32]byte
	_, _ = rand.Read(b[:])
	return b[:]
}

var defaultKBCapSecret = kbCapabilitySecret()

// RegisterKnowledgeRoutes mounts F10 Knowledge Browser read endpoints plus
// Knowledge v2 (DF-07 chunking ingest, DF-09 capability broker & lifecycle saga).
func RegisterKnowledgeRoutes(g fiber.Router, pool *pgxpool.Pool) {
	if g == nil {
		return
	}
	broker := &knowledge.CapabilityBroker{Secret: defaultKBCapSecret}
	var saga *knowledge.LifecycleSagaRunner
	if pool != nil {
		saga = &knowledge.LifecycleSagaRunner{
			Pool: pool,
			Handler: func(_ context.Context, _ knowledge.LifecycleCommand) error {
				return nil
			},
		}
	}

	g.Get("/knowledge/records", func(c fiber.Ctx) error {
		p, ok := auth.PrincipalFrom(c)
		if !ok {
			return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{"error": "unauthorized"})
		}
		if pool == nil {
			return c.JSON(fiber.Map{"items": []KnowledgeRecordItem{}, "storage": "disabled"})
		}
		wsFilter := strings.TrimSpace(c.Query("workspace_id"))
		vaultFilter := strings.TrimSpace(c.Query("vault"))
		q := strings.ToLower(strings.TrimSpace(c.Query("q")))
		limit, _ := strconv.Atoi(c.Query("limit", "50"))
		if limit <= 0 {
			limit = 50
		}
		if limit > 200 {
			limit = 200
		}
		if wsFilter != "" && !principalCanAccess(p, wsFilter) {
			return c.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "unknown workspace"})
		}

		args := []any{}
		conds := []string{"1=1"}
		if wsFilter != "" {
			args = append(args, wsFilter)
			conds = append(conds, fmt.Sprintf("workspace_id = $%d", len(args)))
		} else if len(p.Workspaces) > 0 {
			args = append(args, p.Workspaces)
			conds = append(conds, fmt.Sprintf("workspace_id = ANY($%d)", len(args)))
		} else {
			return c.JSON(fiber.Map{"items": []KnowledgeRecordItem{}, "storage": "postgres"})
		}
		if vaultFilter != "" && vaultFilter != "all" {
			args = append(args, vaultFilter)
			conds = append(conds, fmt.Sprintf("vault = $%d", len(args)))
		}
		if q != "" {
			args = append(args, "%"+q+"%")
			conds = append(conds, fmt.Sprintf("(LOWER(body) LIKE $%d OR LOWER(COALESCE(source,'')) LIKE $%d)", len(args), len(args)))
		}
		args = append(args, limit)
		sqlQuery := fmt.Sprintf(`
			SELECT id, workspace_id, vault, body, COALESCE(source, ''), confidence, token_count, created_at
			  FROM knowledge_records
			 WHERE %s
			 ORDER BY created_at DESC, id DESC
			 LIMIT $%d`, strings.Join(conds, " AND "), len(args))
		rows, err := pool.Query(c.Context(), sqlQuery, args...)
		if err != nil {
			return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "knowledge_query_failed", "detail": err.Error()})
		}
		defer rows.Close()
		items := make([]KnowledgeRecordItem, 0)
		for rows.Next() {
			var it KnowledgeRecordItem
			if err := rows.Scan(&it.ID, &it.WorkspaceID, &it.Vault, &it.Body, &it.Source, &it.Confidence, &it.TokenCount, &it.CreatedAt); err != nil {
				return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "knowledge_scan_failed"})
			}
			items = append(items, it)
		}
		if err := rows.Err(); err != nil {
			return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "knowledge_rows_failed"})
		}
		return c.JSON(fiber.Map{"items": items, "storage": "postgres"})
	})

	// DF-07: Ingest document with Parent-Child or QA chunking + enqueue DF-09 lifecycle saga.
	g.Post("/knowledge/documents", func(c fiber.Ctx) error {
		p, ok := auth.PrincipalFrom(c)
		if !ok {
			return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{"error": "unauthorized"})
		}
		if pool == nil {
			return c.Status(fiber.StatusServiceUnavailable).JSON(fiber.Map{"error": "knowledge_db_unavailable"})
		}
		var body struct {
			WorkspaceID string         `json:"workspace_id"`
			Vault       string         `json:"vault"`
			Title       string         `json:"title"`
			Source      string         `json:"source"`
			Content     string         `json:"content"`
			ChunkMode   string         `json:"chunk_mode"` // parent_child | qa
			Metadata    map[string]any `json:"metadata"`
		}
		if err := c.Bind().Body(&body); err != nil {
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "invalid body"})
		}
		if body.WorkspaceID == "" || !principalCanAccess(p, body.WorkspaceID) {
			return c.Status(fiber.StatusForbidden).JSON(fiber.Map{"error": "workspace_forbidden"})
		}
		if body.Vault == "" {
			body.Vault = "wiki"
		}
		if strings.TrimSpace(body.Title) == "" || strings.TrimSpace(body.Content) == "" {
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "title and content required"})
		}
		docID := kbRandID("kdoc")
		hash := knowledge.DocHash(body.Content)

		var chunks []knowledge.Chunk
		if strings.EqualFold(body.ChunkMode, "qa") {
			chunks = knowledge.SplitQA(body.Content)
		} else {
			chunks = knowledge.SplitParentChild(body.Content, knowledge.ChunkOptions{})
		}

		tx, err := pool.Begin(c.Context())
		if err != nil {
			return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
		}
		defer func() { _ = tx.Rollback(c.Context()) }()

		var persistedID string
		var authzRev int64
		if err := tx.QueryRow(c.Context(), `
INSERT INTO knowledge_documents (id, workspace_id, vault, title, source, doc_hash, content, metadata)
VALUES ($1, $2, $3, $4, $5, $6, $7, COALESCE($8::jsonb, '{}'::jsonb))
ON CONFLICT (workspace_id, vault, doc_hash) DO UPDATE
    SET title = EXCLUDED.title, content = EXCLUDED.content, metadata = EXCLUDED.metadata,
        authz_revision = knowledge_documents.authz_revision + 1, updated_at = NOW()
RETURNING id, authz_revision`, docID, body.WorkspaceID, body.Vault, body.Title, body.Source, hash, body.Content, body.Metadata).Scan(&persistedID, &authzRev); err != nil {
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": err.Error()})
		}
		isReingest := persistedID != docID
		docID = persistedID
		if isReingest {
			if _, err := tx.Exec(c.Context(), `DELETE FROM knowledge_chunks WHERE workspace_id = $1 AND document_id = $2`, body.WorkspaceID, docID); err != nil {
				return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
			}
		}
		if len(chunks) > 0 {
			ordToID := make(map[int]string, len(chunks))
			var batch pgx.Batch
			for _, ch := range chunks {
				cid := kbRandID("kchk")
				ordToID[ch.Ordinal] = cid
				var parentID *string
				if ch.ParentOrdinal >= 0 {
					if pid, ok := ordToID[ch.ParentOrdinal]; ok {
						parentID = &pid
					}
				}
				batch.Queue(`
INSERT INTO knowledge_chunks (id, workspace_id, document_id, parent_chunk_id, chunk_kind, ordinal, heading_path, body, token_count)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`,
					cid, body.WorkspaceID, docID, parentID, ch.Kind, ch.Ordinal, ch.HeadingPath, ch.Body, ch.TokenCount)
			}
			br := tx.SendBatch(c.Context(), &batch)
			for range chunks {
				if _, err := br.Exec(); err != nil {
					_ = br.Close()
					return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
				}
			}
			if err := br.Close(); err != nil {
				return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
			}
		}
		lifecycleOp := "provision"
		if isReingest {
			lifecycleOp = "reindex"
		}
		if _, err := tx.Exec(c.Context(), `
INSERT INTO knowledge_lifecycle_outbox (workspace_id, document_id, op, status)
VALUES ($1, $2, $3, 'pending')`, body.WorkspaceID, docID, lifecycleOp); err != nil {
			return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
		}
		if err := tx.Commit(c.Context()); err != nil {
			return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
		}
		status := fiber.StatusCreated
		if isReingest {
			status = fiber.StatusOK
		}
		return c.Status(status).JSON(fiber.Map{
			"doc_id":         docID,
			"doc_hash":       hash,
			"authz_revision": authzRev,
			"reingested":     isReingest,
			"chunk_count":    len(chunks),
			"outline":        knowledge.ExtractOutline(body.Content),
		})
	})

	// DF-09: Issue short-lived capability token bound to fresh uncached authz_revision.
	g.Post("/knowledge/documents/:id/capability", func(c fiber.Ctx) error {
		p, ok := auth.PrincipalFrom(c)
		if !ok {
			return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{"error": "unauthorized"})
		}
		if pool == nil {
			return c.Status(fiber.StatusServiceUnavailable).JSON(fiber.Map{"error": "knowledge_db_unavailable"})
		}
		var wsID string
		var rev int64
		if err := pool.QueryRow(c.Context(), `
SELECT workspace_id, authz_revision FROM knowledge_documents WHERE id = $1`, c.Params("id")).Scan(&wsID, &rev); err != nil {
			return c.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "not_found"})
		}
		if !principalCanAccess(p, wsID) {
			return c.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "not_found"})
		}
		tok, err := broker.Issue(knowledge.CapabilityToken{
			WorkspaceID:   wsID,
			DocumentID:    c.Params("id"),
			Operation:     "read",
			AuthzRevision: rev,
			PrincipalID:   p.ID,
		}, 60*time.Second)
		if err != nil {
			return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
		}
		return c.JSON(fiber.Map{"token": tok, "authz_revision": rev, "expires_in_seconds": 60})
	})

	// DF-09: Admin dispatch one pending knowledge_lifecycle_outbox item via CAS saga.
	g.Post("/knowledge/lifecycle/dispatch", authz.RequireAdminFlag, func(c fiber.Ctx) error {
		if saga == nil {
			return c.Status(fiber.StatusServiceUnavailable).JSON(fiber.Map{"error": "knowledge_db_unavailable"})
		}
		claimed, err := saga.DispatchOne(c.Context(), "gateway-http", 30*time.Second)
		if err != nil {
			return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
		}
		return c.JSON(fiber.Map{"claimed": claimed})
	})
}
