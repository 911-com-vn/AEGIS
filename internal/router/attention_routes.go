package router

import (
	"github.com/aegis/aegis/internal/auth"
	"context"
	"sort"
	"sync"
	"time"

	"github.com/aegis/aegis/internal/capability"
	"github.com/aegis/aegis/internal/cluster"
	"github.com/aegis/aegis/internal/factory/worker"
	"github.com/gofiber/fiber/v3"
)

const maxAttentionItems = 50

var (
	bgWaitMu sync.RWMutex
	bgWaits  = map[string]worker.BackgroundWait{}
)

// RecordBackgroundWait registers or clears a background command wait descriptor (#196).
func RecordBackgroundWait(w worker.BackgroundWait) {
	bgWaitMu.Lock()
	defer bgWaitMu.Unlock()
	if w.RunID == "" {
		return
	}
	if w.Reason == "" {
		delete(bgWaits, w.RunID)
		return
	}
	bgWaits[w.RunID] = w
}

// AttentionApprovalLister lists pending approvals for the unified Attention Queue.
type AttentionApprovalLister interface {
	List(ctx context.Context, state capability.ApprovalState, workspace string) ([]capability.Approval, error)
}

// InstructionAlert is one report of a factory worker that something it read
// tried to give it instructions.
type InstructionAlert struct {
	ID          string
	WorkspaceID string
	FactoryID   string
	WorkItemID  string
	Title       string // of the work item
	Worker      string
	Count       int
	First       string // the first reported instruction; written by a stranger
	OccurredAt  time.Time
}

// InstructionAlertLister lists the recent alerts, newest first.
type InstructionAlertLister interface {
	InstructionAlerts(ctx context.Context, limit int) ([]InstructionAlert, error)
}

// AttentionItem unifies approvals, failed runs, and operator follow-ups into
// one feed (F17-Δ4 #7, adapted from OpenBot `attention-queue.ts`).
type AttentionItem struct {
	ID          string    `json:"id"`
	Kind        string    `json:"kind"` // approval | failed_run | background_wait | ignored_instructions
	Title       string    `json:"title"`
	Summary     string    `json:"summary"`
	WorkspaceID string    `json:"workspace_id,omitempty"`
	TargetHref  string    `json:"target_href"`
	OccurredAt  time.Time `json:"occurred_at"`
}

// RegisterAttentionRoutes mounts GET /api/v1/attention: the items of the
// workspaces the caller can access.
func RegisterAttentionRoutes(api fiber.Router, approvals AttentionApprovalLister, runs cluster.RunStore, alerts InstructionAlertLister) {
	if api == nil {
		return
	}

	api.Get("/attention", func(c fiber.Ctx) error {
		var items []AttentionItem
		approvalCount := 0
		failedCount := 0
		alertCount := 0

		if approvals != nil {
			if list, err := approvals.List(c.Context(), capability.ApprovalPending, ""); err == nil {
				for _, a := range accessibleApprovals(c, list) {
					approvalCount++
					items = append(items, AttentionItem{
						ID:          "approval:" + a.ID,
						Kind:        "approval",
						Title:       a.Action,
						Summary:     string(a.RiskClass) + " approval pending",
						WorkspaceID: a.WorkspaceID,
						TargetHref:  "/admin/approvals/" + a.ID,
						OccurredAt:  a.CreatedAt,
					})
				}
			}
		}

		if runs != nil {
			if list, err := runs.ListAll(); err == nil {
				for _, r := range accessibleRuns(c, list) {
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

		if alerts != nil {
			if list, err := alerts.InstructionAlerts(c.Context(), maxAttentionItems); err == nil {
				for _, a := range list {
					p, _ := auth.PrincipalFrom(c)
					if !canAccessWorkspace(c, a.WorkspaceID) || !factoryReadable(p, a.WorkspaceID, a.FactoryID) {
						continue
					}
					alertCount++
					items = append(items, AttentionItem{
						ID:          "instructions:" + a.ID,
						Kind:        "ignored_instructions",
						Title:       a.headline(),
						Summary:     a.First,
						WorkspaceID: a.WorkspaceID,
						TargetHref:  "/admin/factories/" + a.FactoryID,
						OccurredAt:  a.OccurredAt,
					})
				}
			}
		}

		bgWaitMu.RLock()
		for _, bw := range bgWaits {
			if !canAccessRun(c, runs, bw.RunID) {
				continue
			}
			items = append(items, AttentionItem{
				ID:         "bgwait:" + bw.RunID,
				Kind:       "background_wait",
				Title:      bw.Command,
				Summary:    bw.Reason,
				TargetHref: "/admin/runs/" + bw.RunID,
				OccurredAt: time.Now().UTC(),
			})
		}
		bgWaitMu.RUnlock()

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
				"alerts":      alertCount,
				"total":       approvalCount + failedCount + alertCount,
			},
		})
	})
}
