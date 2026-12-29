package router

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/factory/intake"
	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type SearchHit struct {
	Kind        string `json:"kind"` // factory | work_item | knowledge | comment
	ID          string `json:"id"`
	WorkspaceID string `json:"workspace_id"`
	Title       string `json:"title"`
	Excerpt     string `json:"excerpt"`
	Href        string `json:"href"`
}

type OperatorInboxItem struct {
	Kind        string `json:"kind"` // approval | work_item_human | work_item_gate | work_item_blocked | factory_proposal | ignored_instructions
	ID          string `json:"id"`
	WorkspaceID string `json:"workspace_id"`
	Title       string `json:"title"`
	Urgency     string `json:"urgency"` // high | normal
	ActionLabel string `json:"action_label"`
	Href        string `json:"href"`
}

type SearchInboxProvider interface {
	Search(ctx context.Context, query string, limit int) ([]SearchHit, error)
	Inbox(ctx context.Context, limit int) ([]OperatorInboxItem, error)
}

type PGSearchInboxProvider struct {
	pool *pgxpool.Pool
}

func NewPGSearchInboxProvider(pool *pgxpool.Pool) *PGSearchInboxProvider {
	if pool == nil {
		return nil
	}
	return &PGSearchInboxProvider{pool: pool}
}

func (p *PGSearchInboxProvider) Search(ctx context.Context, query string, limit int) ([]SearchHit, error) {
	if p == nil || p.pool == nil {
		return []SearchHit{}, nil
	}
	if limit <= 0 || limit > 50 {
		limit = 20
	}
	like := "%" + strings.TrimSpace(query) + "%"
	out := make([]SearchHit, 0, limit)

	rows, err := p.pool.Query(ctx, `
		SELECT id, workspace_id, name, coalesce(description, '')
		FROM factories
		WHERE name ILIKE $1 OR coalesce(description, '') ILIKE $1
		ORDER BY updated_at DESC LIMIT $2
	`, like, limit)
	if err == nil {
		for rows.Next() {
			var id, ws, name, desc string
			if rows.Scan(&id, &ws, &name, &desc) == nil {
				out = append(out, SearchHit{Kind: "factory", ID: id, WorkspaceID: ws, Title: name, Excerpt: desc, Href: "/admin/factories/" + id})
			}
		}
		rows.Close()
	}

	rows2, err := p.pool.Query(ctx, `
		SELECT id, factory_id, workspace_id, title, left(coalesce(body, ''), 160)
		FROM work_items
		WHERE title ILIKE $1 OR coalesce(body, '') ILIKE $1
		ORDER BY updated_at DESC LIMIT $2
	`, like, limit)
	if err == nil {
		for rows2.Next() {
			var id, fid, ws, title, excerpt string
			if rows2.Scan(&id, &fid, &ws, &title, &excerpt) == nil {
				out = append(out, SearchHit{Kind: "work_item", ID: id, WorkspaceID: ws, Title: title, Excerpt: excerpt, Href: "/admin/factories/" + fid})
			}
		}
		rows2.Close()
	}

	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (p *PGSearchInboxProvider) Inbox(ctx context.Context, limit int) ([]OperatorInboxItem, error) {
	if p == nil || p.pool == nil {
		return []OperatorInboxItem{}, nil
	}
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	out := make([]OperatorInboxItem, 0, limit)

	rows, err := p.pool.Query(ctx, `
		SELECT id, factory_id, workspace_id, title, state
		FROM work_items
		WHERE state IN ('awaiting_human', 'awaiting_gate', 'blocked')
		ORDER BY updated_at DESC LIMIT $1
	`, limit)
	if err == nil {
		for rows.Next() {
			var id, fid, ws, title, st string
			if rows.Scan(&id, &fid, &ws, &title, &st) == nil {
				urgency := "normal"
				action := "Inspect"
				kind := "work_item_" + st
				if st == "awaiting_gate" {
					urgency = "high"
					action = "Review gate"
				} else if st == "awaiting_human" {
					urgency = "high"
					action = "Answer question"
				}
				out = append(out, OperatorInboxItem{
					Kind: kind, ID: id, WorkspaceID: ws, Title: title,
					Urgency: urgency, ActionLabel: action, Href: "/admin/factories/" + fid,
				})
			}
		}
		rows.Close()
	}

	if rows, err := p.pool.Query(ctx, `
		SELECT id, factory_id, workspace_id, title FROM factory_proposals
		WHERE state = 'waiting' AND created_at > NOW() - $2::interval ORDER BY created_at DESC LIMIT $1`, limit, intake.ProposalTTL); err == nil {
		for rows.Next() {
			var id, fid, ws, title string
			if rows.Scan(&id, &fid, &ws, &title) == nil {
				out = append(out, OperatorInboxItem{
					Kind: "factory_proposal", ID: id, WorkspaceID: ws, Title: title,
					Urgency: "normal", ActionLabel: "Accept or refuse", Href: "/admin/factories/" + fid,
				})
			}
		}
		rows.Close()
	}

	if alerts, err := p.InstructionAlerts(ctx, limit); err == nil {
		for _, a := range alerts {
			title := a.headline()
			if a.First != "" {
				title += " — " + a.First
			}
			out = append(out, OperatorInboxItem{
				Kind: "ignored_instructions", ID: a.WorkItemID + "#" + a.ID, WorkspaceID: a.WorkspaceID, Title: title,
				Urgency: "high", ActionLabel: "Inspect", Href: "/admin/factories/" + a.FactoryID,
			})
		}
	}

	rowsP, err := p.pool.Query(ctx, `
		SELECT q.id, s.workspace_id, s.owner_id, q.path
		FROM playbook_proposals q JOIN page_spaces s ON s.id = q.space_id
		WHERE q.state = 'pending' ORDER BY q.created_at DESC LIMIT $1`, limit)
	if err == nil {
		for rowsP.Next() {
			var id, ws, factory, path string
			if rowsP.Scan(&id, &ws, &factory, &path) == nil {
				href := "/admin/knowledge"
				if factory != "" {
					href = "/admin/factories/" + factory + "?tab=playbooks"
				}
				out = append(out, OperatorInboxItem{
					Kind: "playbook_proposal", ID: id, WorkspaceID: ws, Title: "An agent proposes a change to the playbook " + path,
					Urgency: "normal", ActionLabel: "Review change", Href: href,
				})
			}
		}
		rowsP.Close()
	}

	// Wave Org-3: Surface pending workspace join requests in Operator Inbox.
	rowsJ, err := p.pool.Query(ctx, `
		SELECT id, workspace_id, request_type, coalesce(NULLIF(agent_name, ''), NULLIF(email_snapshot, ''), principal_id, id)
		FROM join_requests
		WHERE status = 'pending_approval'
		ORDER BY created_at DESC LIMIT $1
	`, limit)
	if err == nil {
		for rowsJ.Next() {
			var id, ws, reqType, label string
			if rowsJ.Scan(&id, &ws, &reqType, &label) == nil {
				out = append(out, OperatorInboxItem{
					Kind:        "join_request_pending",
					ID:          id,
					WorkspaceID: ws,
					Title:       "Join request (" + reqType + "): " + label,
					Urgency:     "high",
					ActionLabel: "Review join request",
					Href:        "/admin/workspaces",
				})
			}
		}
		rowsJ.Close()
	}
	return out, nil
}

// headline says what happened in our words, without the stranger's text.
func (a InstructionAlert) headline() string {
	return fmt.Sprintf("Worker %s ignored %d instruction(s) found in what it read: %s", a.Worker, a.Count, a.Title)
}

// InstructionAlerts implements InstructionAlertLister over the work item
// timeline. An alert is shown for a week.
func (p *PGSearchInboxProvider) InstructionAlerts(ctx context.Context, limit int) ([]InstructionAlert, error) {
	if p == nil || p.pool == nil {
		return nil, nil
	}
	rows, err := p.pool.Query(ctx, `
		SELECT e.id::text, w.workspace_id, w.factory_id, w.id, w.title, e.actor_id, COALESCE((e.payload->>'count')::int, 0),
			concat_ws(': ', NULLIF(e.payload->'instructions'->0->>'where', ''), NULLIF(e.payload->'instructions'->0->>'what', '')), e.occurred_at
		FROM work_item_events e JOIN work_items w ON w.id = e.work_item_id
		WHERE e.type = 'stage.ignored_instructions' AND e.occurred_at > NOW() - INTERVAL '7 days'
		ORDER BY e.occurred_at DESC LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (InstructionAlert, error) {
		var a InstructionAlert
		err := row.Scan(&a.ID, &a.WorkspaceID, &a.FactoryID, &a.WorkItemID, &a.Title, &a.Worker, &a.Count, &a.First, &a.OccurredAt)
		return a, err
	})
}

// RegisterSearchAndInboxRoutes mounts GET /api/v1/search (#14) and
// GET /api/v1/inbox (#15) with strict workspace ACL filtering (Paperclip Wave 9).
func RegisterSearchAndInboxRoutes(api fiber.Router, provider SearchInboxProvider) {
	if api == nil || provider == nil {
		return
	}

	api.Get("/search", func(c fiber.Ctx) error {
		p, ok := auth.PrincipalFrom(c)
		if !ok {
			return c.Status(http.StatusUnauthorized).JSON(fiber.Map{"error": "unauthorized"})
		}
		q := strings.TrimSpace(c.Query("q"))
		if q == "" {
			return c.JSON(fiber.Map{"query": "", "items": []SearchHit{}})
		}
		hits, err := provider.Search(c.Context(), q, 25)
		if err != nil {
			return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
		}
		visible := make([]SearchHit, 0, len(hits))
		for _, h := range hits {
			if p.HasWorkspaceAccess(h.WorkspaceID) {
				visible = append(visible, h)
			}
		}
		return c.JSON(fiber.Map{"query": q, "items": visible})
	})

	api.Get("/inbox", func(c fiber.Ctx) error {
		p, ok := auth.PrincipalFrom(c)
		if !ok {
			return c.Status(http.StatusUnauthorized).JSON(fiber.Map{"error": "unauthorized"})
		}
		items, err := provider.Inbox(c.Context(), 50)
		if err != nil {
			return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
		}
		visible := make([]OperatorInboxItem, 0, len(items))
		for _, it := range items {
			if p.HasWorkspaceAccess(it.WorkspaceID) {
				visible = append(visible, it)
			}
		}
		return c.JSON(fiber.Map{"total": len(visible), "items": visible})
	})
}
