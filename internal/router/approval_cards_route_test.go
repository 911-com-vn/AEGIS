package router

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gofiber/fiber/v3"
)

// GET /approvals/cards is registered after /approvals/:id and must still be reached.
func TestApprovalByIDLeavesCardsRouteReachable(t *testing.T) {
	app := fiber.New()
	registerGetApprovalByID(app, nil)
	app.Get("/approvals/cards", func(c fiber.Ctx) error { return c.SendStatus(http.StatusOK) })
	res, err := app.Test(httptest.NewRequest(http.MethodGet, "/approvals/cards", nil))
	if err != nil {
		t.Fatal(err)
	}
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status %d", res.StatusCode)
	}
}
