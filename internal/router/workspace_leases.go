package router

import (
	"context"
	"sync"
	"time"

	"github.com/aegis/aegis/internal/authz"
	"github.com/gofiber/fiber/v3"
)

// LeaseRecord represents a read-only view of an advisory workspace/resource lease (§6.1 / §13.4).
type LeaseRecord struct {
	Resource  string    `json:"resource"`
	Holder    string    `json:"holder"`
	RunID     string    `json:"run_id,omitempty"`
	ExpiresAt time.Time `json:"expires_at"`
}

// WorkspaceLeaseLister supplies active advisory leases for a workspace.
type WorkspaceLeaseLister func(ctx context.Context, workspaceID string) ([]LeaseRecord, error)

var (
	leaseListerMu sync.RWMutex
	leaseListerFn WorkspaceLeaseLister
)

// SetWorkspaceLeaseLister wires a live lease provider (e.g. NATS JetStream KV).
func SetWorkspaceLeaseLister(fn WorkspaceLeaseLister) {
	leaseListerMu.Lock()
	defer leaseListerMu.Unlock()
	leaseListerFn = fn
}

func registerWorkspaceLeaseRoutes(api fiber.Router) {
	// GET /api/v1/workspaces/:id/leases — read-only advisory lease view (§6.1).
	api.Get("/workspaces/:id/leases", authz.RequireAdminFlag, func(c fiber.Ctx) error {
		wsID := c.Params("id")
		leaseListerMu.RLock()
		fn := leaseListerFn
		leaseListerMu.RUnlock()
		if fn == nil {
			return c.JSON(fiber.Map{
				"workspace_id": wsID,
				"items":        []LeaseRecord{},
				"source":       "unwired",
			})
		}
		items, err := fn(c.Context(), wsID)
		if err != nil {
			return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
		}
		if items == nil {
			items = []LeaseRecord{}
		}
		return c.JSON(fiber.Map{
			"workspace_id": wsID,
			"items":        items,
			"source":       "live",
		})
	})
}
