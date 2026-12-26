package router

import (
	"strconv"
	"time"

	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/authz"
	"github.com/gofiber/fiber/v3"
)

// registerAuditVerifyRoute mounts GET /api/v1/audit/verify (admin-only) so
// operators can validate the SHA-256 hash chain directly from the Console.
func registerAuditVerifyRoute(api fiber.Router, ledger audit.Ledger) {
	api.Get("/audit/verify", authz.RequireAdminFlag, func(c fiber.Ctx) error {
		limit, _ := strconv.Atoi(c.Query("limit", "5000"))
		if limit <= 0 {
			limit = 5000
		}
		if limit > 50000 {
			limit = 50000
		}
		verifiedAt := time.Now().UTC().Format(time.RFC3339Nano)
		if ledger == nil {
			return c.JSON(fiber.Map{
				"ok":          true,
				"checked":     0,
				"broken_at":   -1,
				"verified_at": verifiedAt,
			})
		}
		rows, err := ledger.ReplayChain(c.Context(), 0, limit)
		if err != nil {
			return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{
				"error": err.Error(),
			})
		}
		brokenAt, expected, actual := audit.VerifyChain(rows)
		resp := fiber.Map{
			"ok":          brokenAt == -1,
			"checked":     len(rows),
			"broken_at":   brokenAt,
			"verified_at": verifiedAt,
		}
		if brokenAt >= 0 {
			resp["expected_hash"] = audit.EncodeHash(expected)
			resp["actual_hash"] = audit.EncodeHash(actual)
			if brokenAt < len(rows) {
				resp["broken_id"] = "aud_" + strconv.FormatInt(rows[brokenAt].Seq, 10)
			}
		}
		return c.JSON(resp)
	})
}
