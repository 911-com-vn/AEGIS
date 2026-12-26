package router

import (
	"sort"
	"strings"
	"time"

	"github.com/aegis/aegis/internal/authz"
	"github.com/aegis/aegis/internal/metrics"
	"github.com/gofiber/fiber/v3"
)

// InterventionRow is one aggregated series from aegis_interventions_total (F12 D4).
type InterventionRow struct {
	WorkspaceID string  `json:"workspace_id"`
	Lane        string  `json:"lane"`
	Kind        string  `json:"kind"`
	Count       float64 `json:"count"`
}

// registerInterventionsRoute mounts GET /api/v1/system/interventions (admin-only),
// reading live counters from metrics.Default without requiring any new SQL table.
func registerInterventionsRoute(api fiber.Router) {
	api.Get("/system/interventions", authz.RequireAdminFlag, func(c fiber.Ctx) error {
		wsFilter := strings.TrimSpace(c.Query("workspace_id"))
		kindFilter := strings.TrimSpace(c.Query("kind"))
		items := make([]InterventionRow, 0)
		var total float64
		if metrics.Default != nil && metrics.Default.Reg != nil {
			mfs, _ := metrics.Default.Reg.Gather()
			for _, mf := range mfs {
				if mf.GetName() != "aegis_interventions_total" {
					continue
				}
				for _, m := range mf.GetMetric() {
					var ws, lane, kind string
					for _, lp := range m.GetLabel() {
						switch lp.GetName() {
						case "workspace_id":
							ws = lp.GetValue()
						case "lane":
							lane = lp.GetValue()
						case "kind":
							kind = lp.GetValue()
						}
					}
					if wsFilter != "" && ws != wsFilter {
						continue
					}
					if kindFilter != "" && kind != kindFilter {
						continue
					}
					val := m.GetCounter().GetValue()
					total += val
					items = append(items, InterventionRow{
						WorkspaceID: ws,
						Lane:        lane,
						Kind:        kind,
						Count:       val,
					})
				}
			}
		}
		sort.Slice(items, func(i, j int) bool {
			if items[i].Count != items[j].Count {
				return items[i].Count > items[j].Count
			}
			return items[i].WorkspaceID+items[i].Kind < items[j].WorkspaceID+items[j].Kind
		})
		return c.JSON(fiber.Map{
			"items":       items,
			"total":       total,
			"gathered_at": time.Now().UTC().Format(time.RFC3339Nano),
		})
	})
}
