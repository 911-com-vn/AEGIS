package router

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/authz"
	"github.com/aegis/aegis/internal/factory/metrics"
	"github.com/gofiber/fiber/v3"
)

// FactoryDigestSource builds a Postgres-backed Morning Digest for a factory (F20-Δ5).
type FactoryDigestSource interface {
	BuildDigest(ctx context.Context, factoryID string, windowHours int) (metrics.MorningDigest, error)
}

// FactoryDigestSourceFunc adapts a function to FactoryDigestSource.
type FactoryDigestSourceFunc func(ctx context.Context, factoryID string, windowHours int) (metrics.MorningDigest, error)

func (f FactoryDigestSourceFunc) BuildDigest(ctx context.Context, factoryID string, windowHours int) (metrics.MorningDigest, error) {
	return f(ctx, factoryID, windowHours)
}

// RegisterFactoryDigestRoutes mounts GET /api/v1/factories/:id/digest (F20-Δ5).
func RegisterFactoryDigestRoutes(g fiber.Router, store FactoryStore, digest FactoryDigestSource) {
	if g == nil || store == nil || digest == nil {
		return
	}
	g.Get("/factories/:id/digest", authz.RequireScope(authz.ScopeFactoryRead), factoryHandler(func(c fiber.Ctx) error {
		return factoryDigest(c, store, digest)
	}))
}

func factorySetPaused(c fiber.Ctx, ledger audit.Ledger, store FactoryStore, paused bool) error {
	p, err := factoryRequireHuman(c)
	if err != nil {
		return err
	}
	f, err := factoryLoad(c, store, c.Params("id"), p)
	if err != nil {
		return err
	}
	ps, ok := store.(FactoryPauseStore)
	if !ok {
		return factoryErr(c, http.StatusNotImplemented, "pause_unsupported")
	}
	var body struct {
		Reason string `json:"reason"`
	}
	if len(c.Body()) > 0 {
		if len(c.Body()) > 16<<10 {
			return factoryErr(c, http.StatusRequestEntityTooLarge, "invalid_request")
		}
		if err := json.Unmarshal(c.Body(), &body); err != nil {
			return factoryErr(c, http.StatusBadRequest, "invalid_request")
		}
	}
	updated, err := ps.SetPaused(c.Context(), f.ID, paused, p.ID, body.Reason)
	if err != nil {
		return err
	}
	action := "factory.resumed"
	if paused {
		action = "factory.paused"
	}
	if ledger != nil {
		_, _ = ledger.Append(c.Context(), audit.Event{
			OccurredAt:  time.Now().UTC(),
			WorkspaceID: f.WorkspaceID,
			TaskID:      "fac:" + f.ID,
			PrincipalID: p.ID,
			Action:      action,
			Outcome:     "ok",
			Command:     strings.TrimSpace(body.Reason),
		})
	}
	return c.JSON(fiber.Map{"factory": updated})
}

func factoryDigest(c fiber.Ctx, store FactoryStore, digest FactoryDigestSource) error {
	p, err := factoryPrincipal(c)
	if err != nil {
		return err
	}
	f, err := factoryLoad(c, store, c.Params("id"), p)
	if err != nil {
		return err
	}
	hours := 12
	if raw := strings.TrimSpace(c.Query("hours")); raw != "" {
		if n, convErr := strconv.Atoi(raw); convErr == nil && n >= 1 && n <= 168 {
			hours = n
		}
	}
	out, err := digest.BuildDigest(c.Context(), f.ID, hours)
	if err != nil {
		return err
	}
	if strings.EqualFold(strings.TrimSpace(c.Query("format")), "markdown") {
		c.Set("Content-Type", "text/markdown; charset=utf-8")
		return c.SendString(out.Markdown)
	}
	return c.JSON(out)
}
