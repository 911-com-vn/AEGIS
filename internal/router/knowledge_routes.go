package router

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/aegis/aegis/internal/auth"
	"github.com/gofiber/fiber/v3"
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

// RegisterKnowledgeRoutes mounts F10 Knowledge Browser read endpoints.
func RegisterKnowledgeRoutes(g fiber.Router, pool *pgxpool.Pool) {
	if g == nil {
		return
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
}
