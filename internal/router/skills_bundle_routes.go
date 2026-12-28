package router

import (
	"context"
	"net/http"
	"strconv"
	"strings"

	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/authz"
	"github.com/aegis/aegis/internal/factory/definition"
	"github.com/aegis/aegis/internal/factory/worker"
	"github.com/gofiber/fiber/v3"
)

// SkillFactoryLookup resolves a factory's workspace for ACL checks on
// factory-scoped skill/worker instruction revision routes.
type SkillFactoryLookup interface {
	GetFactory(ctx context.Context, factoryID string) (definition.Factory, error)
}

// RegisterSkillsAndBundleRoutes mounts Skill Version History (#10), Saved Eval
// Inputs (#11), Worker Instruction Revisions (#12), and Portable Factory .zip
// Export/Import (#13) endpoints (Paperclip Wave 8).
func RegisterSkillsAndBundleRoutes(api fiber.Router, studio *worker.SkillStudioStore) {
	RegisterSkillsAndBundleRoutesWithFactory(api, studio, nil)
}

// RegisterSkillsAndBundleRoutesWithFactory mounts Wave 8 routes with factory
// workspace lookup for strict multi-tenant ACL enforcement.
func RegisterSkillsAndBundleRoutesWithFactory(api fiber.Router, studio *worker.SkillStudioStore, factories SkillFactoryLookup) {
	if api == nil || studio == nil {
		return
	}

	requireWs := func(c fiber.Ctx, ws string) (auth.Principal, string, bool) {
		p, ok := auth.PrincipalFrom(c)
		if !ok || p.ID == "" {
			_ = c.Status(http.StatusUnauthorized).JSON(fiber.Map{"error": "unauthorized"})
			return auth.Principal{}, "", false
		}
		ws = strings.TrimSpace(ws)
		if ws == "" {
			ws = "ws_default"
		}
		if !p.HasWorkspaceAccess(ws) {
			_ = c.Status(http.StatusNotFound).JSON(fiber.Map{"error": "workspace_not_found"})
			return auth.Principal{}, "", false
		}
		c.Locals("audit.workspace_id", ws)
		return p, ws, true
	}

	api.Get("/skills/:name/revisions", authz.RequireScope(authz.ScopeFactoryRead), func(c fiber.Ctx) error {
		_, ws, ok := requireWs(c, c.Query("workspace_id", "ws_default"))
		if !ok {
			return nil
		}
		return c.JSON(fiber.Map{"revisions": studio.ListRevisions(ws, c.Params("name"))})
	})

	api.Post("/skills/:name/revisions", authz.RequireScope(authz.ScopeFactoryWrite), func(c fiber.Ctx) error {
		var body struct {
			WorkspaceID string `json:"workspace_id"`
			Content     string `json:"content"`
			ChangeNote  string `json:"change_note"`
		}
		if err := c.Bind().Body(&body); err != nil || strings.TrimSpace(body.Content) == "" {
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "content_required"})
		}
		p, ws, ok := requireWs(c, body.WorkspaceID)
		if !ok {
			return nil
		}
		rev := studio.SaveRevision(ws, c.Params("name"), body.Content, body.ChangeNote, p.ID)
		return c.Status(http.StatusCreated).JSON(fiber.Map{"revision": rev})
	})

	api.Post("/skills/:name/revisions/:version/restore", authz.RequireScope(authz.ScopeFactoryWrite), func(c fiber.Ctx) error {
		p, ws, ok := requireWs(c, c.Query("workspace_id", "ws_default"))
		if !ok {
			return nil
		}
		ver, err := strconv.Atoi(c.Params("version"))
		if err != nil || ver <= 0 {
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "invalid_version"})
		}
		rev, err := studio.RestoreRevision(ws, c.Params("name"), ver, p.ID)
		if err != nil {
			return c.Status(http.StatusNotFound).JSON(fiber.Map{"error": err.Error()})
		}
		return c.Status(http.StatusCreated).JSON(fiber.Map{"revision": rev})
	})

	api.Get("/skills/:name/eval-inputs", authz.RequireScope(authz.ScopeFactoryRead), func(c fiber.Ctx) error {
		p, ok := auth.PrincipalFrom(c)
		if !ok || p.ID == "" {
			return c.Status(http.StatusUnauthorized).JSON(fiber.Map{"error": "unauthorized"})
		}
		ws := strings.TrimSpace(c.Query("workspace_id"))
		if ws != "" && !p.HasWorkspaceAccess(ws) {
			return c.Status(http.StatusNotFound).JSON(fiber.Map{"error": "workspace_not_found"})
		}
		all := studio.ListEvalInputs(ws, c.Params("name"))
		visible := make([]worker.SkillEvalInput, 0, len(all))
		for _, ev := range all {
			if p.HasWorkspaceAccess(ev.WorkspaceID) {
				visible = append(visible, ev)
			}
		}
		return c.JSON(fiber.Map{"eval_inputs": visible})
	})

	api.Post("/skills/:name/eval-inputs", authz.RequireScope(authz.ScopeFactoryWrite), func(c fiber.Ctx) error {
		var body worker.SkillEvalInput
		if err := c.Bind().Body(&body); err != nil || strings.TrimSpace(body.Title) == "" {
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "title_required"})
		}
		p, ws, ok := requireWs(c, body.WorkspaceID)
		if !ok {
			return nil
		}
		body.SkillName = c.Params("name")
		body.WorkspaceID = ws
		body.CreatedBy = p.ID
		return c.Status(http.StatusCreated).JSON(fiber.Map{"eval_input": studio.SaveEvalInput(body)})
	})

	api.Post("/skills/:name/eval-inputs/:id/run", authz.RequireScope(authz.ScopeFactoryWrite), func(c fiber.Ctx) error {
		p, ok := auth.PrincipalFrom(c)
		if !ok || p.ID == "" {
			return c.Status(http.StatusUnauthorized).JSON(fiber.Map{"error": "unauthorized"})
		}
		var body struct {
			CandidateOutput string `json:"candidate_output"`
		}
		if err := c.Bind().Body(&body); err != nil {
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "invalid_json"})
		}
		existing, found := studio.GetEvalInput(c.Params("id"))
		if !found || existing.SkillName != c.Params("name") || !p.HasWorkspaceAccess(existing.WorkspaceID) {
			return c.Status(http.StatusNotFound).JSON(fiber.Map{"error": worker.ErrEvalInputNotFound.Error()})
		}
		c.Locals("audit.workspace_id", existing.WorkspaceID)
		ev, passed, err := studio.RunEvalInput(existing.ID, body.CandidateOutput)
		if err != nil {
			return c.Status(http.StatusNotFound).JSON(fiber.Map{"error": err.Error()})
		}
		return c.JSON(fiber.Map{"eval_input": ev, "passed": passed})
	})

	api.Get("/factories/:id/workers/:worker/revisions", authz.RequireScope(authz.ScopeFactoryRead), func(c fiber.Ctx) error {
		p, ok := auth.PrincipalFrom(c)
		if !ok || p.ID == "" {
			return c.Status(http.StatusUnauthorized).JSON(fiber.Map{"error": "unauthorized"})
		}
		facID := c.Params("id")
		if factories != nil {
			fac, err := factories.GetFactory(c.Context(), facID)
			if err != nil || !p.HasWorkspaceAccess(fac.WorkspaceID) {
				return c.Status(http.StatusNotFound).JSON(fiber.Map{"error": "factory_not_found"})
			}
			c.Locals("audit.workspace_id", fac.WorkspaceID)
		} else if !authz.HasAdminFlag(p) {
			return c.Status(http.StatusNotFound).JSON(fiber.Map{"error": "factory_not_found"})
		}
		return c.JSON(fiber.Map{"revisions": studio.ListInstructionRevisions(facID, c.Params("worker"))})
	})

	api.Post("/factories/export-zip", authz.RequireScope(authz.ScopeFactoryRead), func(c fiber.Ctx) error {
		var body struct {
			Files map[string]string `json:"files"`
		}
		if err := c.Bind().Body(&body); err != nil || len(body.Files) == 0 {
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "files_required"})
		}
		zipBytes, scrubbed, err := definition.ExportBundleZip(body.Files)
		if err != nil {
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": err.Error()})
		}
		c.Set("Content-Type", "application/zip")
		c.Set("X-AEGIS-Secrets-Scrubbed", strconv.Itoa(scrubbed))
		return c.Send(zipBytes)
	})
}
