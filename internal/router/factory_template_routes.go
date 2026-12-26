package router

import (
	"context"
	"errors"
	"net/http"

	"github.com/gofiber/fiber/v3"

	"github.com/aegis/aegis/internal/factory/definition"
	"github.com/aegis/aegis/internal/factory/plan"
	"github.com/aegis/aegis/internal/factory/templates"
)

// FactoryPlanner builds the dry run of one definition snapshot.
type FactoryPlanner interface {
	DryRun(ctx context.Context, snap definition.Snapshot) (plan.Plan, error)
}

// RegisterFactoryTemplateRoutes mounts the shipped templates and, when a
// planner is wired, the dry run of a factory's active definition.
func RegisterFactoryTemplateRoutes(g fiber.Router, store FactoryStore, planner FactoryPlanner) {
	if g == nil || store == nil {
		return
	}
	g.Get("/factory-templates", factoryHandler(func(c fiber.Ctx) error {
		if _, err := factoryPrincipal(c); err != nil {
			return err
		}
		return c.JSON(fiber.Map{"items": templates.List()})
	}))
	if planner == nil {
		return
	}
	g.Post("/factories/:id/dry-run", factoryHandler(func(c fiber.Ctx) error {
		p, err := factoryPrincipal(c)
		if err != nil {
			return err
		}
		f, err := factoryLoad(c, store, c.Params("id"), p)
		if err != nil {
			return err
		}
		snap, err := factorySnapshotForFactory(c.Context(), store, f.ID, f.DefinitionID)
		if err != nil || snap.ID == "" {
			return factoryErr(c, http.StatusConflict, "no_active_definition")
		}
		out, err := planner.DryRun(c.Context(), snap)
		if err != nil {
			return c.Status(http.StatusUnprocessableEntity).JSON(fiber.Map{"error": "blueprint_invalid", "detail": err.Error()})
		}
		return c.JSON(fiber.Map{"definition_id": snap.ID, "plan": out})
	}))
}

// factoryTemplateFiles renders a template into the files of a create request.
func factoryTemplateFiles(id, repository string) ([]factoryFileInput, error) {
	rendered, err := templates.Render(id, repository)
	if errors.Is(err, templates.ErrUnknown) {
		return nil, factoryHTTPError{http.StatusBadRequest, "template_unknown"}
	}
	if errors.Is(err, templates.ErrRepository) {
		return nil, factoryHTTPError{http.StatusBadRequest, "repository_invalid"}
	}
	if err != nil {
		return nil, err
	}
	out := make([]factoryFileInput, 0, len(rendered))
	for _, f := range rendered {
		out = append(out, factoryFileInput{Path: f.Path, Content: string(f.Content)})
	}
	return out, nil
}
