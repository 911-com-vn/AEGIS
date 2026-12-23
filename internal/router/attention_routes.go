package router

import (
	"context"
	"sort"
	"time"

	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/capability"
	"github.com/aegis/aegis/internal/cluster"
	"github.com/gofiber/fiber/v3"
)

const maxAttentionItems = 50

// AttentionApprovalLister lists pending approvals for the unified Attention Queue.
type AttentionApprovalLister interface {
	List(ctx context.Context, state capability.ApprovalState, workspace string) ([]capability.Approval, error)
}

// AttentionItem unifies approvals, failed runs, and operator follow-ups into
// one feed (F17-Δ4 #7, adapted from OpenBot `attention-queue.ts`).
type AttentionItem struct {
	ID          string    `json:"id"`
	Kind        string    `json:"kind"` // approval | failed_run
	Title       string    `json:"title"`
	Summary     string    `json:"summary"`
	WorkspaceID string    `json:"workspace_id,omitempty"`
	TargetHref  string    `json:"target_href"`
	OccurredAt  time.Time `json:"occurred_at"`
}

// RegisterAttentionRoutes mounts GET /api/v1/attention (authenticated).
func RegisterAttentionRoutes(app *fiber.App, idp auth.IdentityProvider, ledger audit.Ledger, approvals AttentionApprovalLister, runs cluster.RunStore) {
	api := app.Group("/api/v1", auth.RequireBearerHandler(idp), audit.RecordMiddlewareFor(ledger))

	api.Get("/attention", func(c fiber.Ctx) error {
		var items []AttentionItem
		approvalCount := 0
		failedCount := 0

		if approvals != nil {
			if list, err := approvals.List(c.Context(), capability.ApprovalPending, ""); err == nil {
				for _, a := range list {
					approvalCount++
					items = append(items, AttentionItem{
						ID:          "approval:" + a.ID,
						Kind:        "approval",
						Title:       a.Action,
						Summary:     string(a.RiskClass) + " approval pending",
						WorkspaceID: a.WorkspaceID,
						TargetHref:  "/admin/approvals",
						OccurredAt:  a.CreatedAt,
					})
				}
			}
		}

		if runs != nil {
			if list, err := runs.ListAll(); err == nil {
				for _, r := range list {
					if r.Status != cluster.RunFailed && r.Status != cluster.RunOrphaned {
						continue
					}
					failedCount++
					ts := r.UpdatedAt
					if ts.IsZero() {
						ts = r.CreatedAt
					}
					items = append(items, AttentionItem{
						ID:          "run:" + r.RunID,
						Kind:        "failed_run",
						Title:       r.RunID,
						Summary:     r.PromptPreview,
						WorkspaceID: r.WorkspaceID,
						TargetHref:  "/admin/runs/" + r.RunID,
						OccurredAt:  ts,
					})
				}
			}
		}

		sort.Slice(items, func(i, j int) bool {
			return items[i].OccurredAt.After(items[j].OccurredAt)
		})
		if len(items) > maxAttentionItems {
			items = items[:maxAttentionItems]
		}
		if items == nil {
			items = []AttentionItem{}
		}
		return c.JSON(fiber.Map{
			"items": items,
			"counts": fiber.Map{
				"approvals":   approvalCount,
				"failed_runs": failedCount,
				"total":       approvalCount + failedCount,
			},
		})
	})
}
