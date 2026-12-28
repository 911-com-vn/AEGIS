package router

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/authz"
	"github.com/aegis/aegis/internal/factory/definition"
	"github.com/aegis/aegis/internal/factory/worker"
	"github.com/gofiber/fiber/v3"
)

// RegisterSkillsAndBundleRoutes mounts Skill Version History (#10), Saved Eval
// Inputs (#11), Worker Instruction Revisions (#12), and Portable Factory .zip
// Export/Import (#13) endpoints (Paperclip Wave 8).
func RegisterSkillsAndBundleRoutes(api fiber.Router, studio *worker.SkillStudioStore) {
	if api == nil || studio == nil {
		return
	}

	api.Get("/skills/:name/revisions", authz.RequireScope(authz.ScopeFactoryRead), func(c fiber.Ctx) error {
		ws := c.Query("workspace_id", "ws_default")
		return c.JSON(fiber.Map{"revisions": studio.ListRevisions(ws, c.Params("name"))})
	})

	api.Post("/skills/:name/revisions", authz.RequireScope(authz.ScopeFactoryWrite), func(c fiber.Ctx) error {
		p, _ := auth.PrincipalFrom(c)
		var body struct {
			WorkspaceID string `json:"workspace_id"`
			Content     string `json:"content"`
			ChangeNote  string `json:"change_note"`
		}
		if err := c.Bind().Body(&body); err != nil || strings.TrimSpace(body.Content) == "" {
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "content_required"})
		}
		ws := strings.TrimSpace(body.WorkspaceID)
		if ws == "" {
			ws = "ws_default"
		}
		rev := studio.SaveRevision(ws, c.Params("name"), body.Content, body.ChangeNote, p.ID)
		return c.Status(http.StatusCreated).JSON(fiber.Map{"revision": rev})
	})

	api.Post("/skills/:name/revisions/:version/restore", authz.RequireScope(authz.ScopeFactoryWrite), func(c fiber.Ctx) error {
		p, _ := auth.PrincipalFrom(c)
		ver, err := strconv.Atoi(c.Params("version"))
		if err != nil || ver <= 0 {
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "invalid_version"})
		}
		ws := c.Query("workspace_id", "ws_default")
		rev, err := studio.RestoreRevision(ws, c.Params("name"), ver, p.ID)
		if err != nil {
			return c.Status(http.StatusNotFound).JSON(fiber.Map{"error": err.Error()})
		}
		return c.Status(http.StatusCreated).JSON(fiber.Map{"revision": rev})
	})

	api.Get("/skills/:name/eval-inputs", authz.RequireScope(authz.ScopeFactoryRead), func(c fiber.Ctx) error {
		return c.JSON(fiber.Map{"eval_inputs": studio.ListEvalInputs(c.Query("workspace_id"), c.Params("name"))})
	})

	api.Post("/skills/:name/eval-inputs", authz.RequireScope(authz.ScopeFactoryWrite), func(c fiber.Ctx) error {
		p, _ := auth.PrincipalFrom(c)
		var body worker.SkillEvalInput
		if err := c.Bind().Body(&body); err != nil || strings.TrimSpace(body.Title) == "" {
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "title_required"})
		}
		body.SkillName = c.Params("name")
		if body.WorkspaceID == "" {
			body.WorkspaceID = "ws_default"
		}
		body.CreatedBy = p.ID
		return c.Status(http.StatusCreated).JSON(fiber.Map{"eval_input": studio.SaveEvalInput(body)})
	})

	api.Post("/skills/:name/eval-inputs/:id/run", authz.RequireScope(authz.ScopeFactoryWrite), func(c fiber.Ctx) error {
		var body struct {
			CandidateOutput string `json:"candidate_output"`
		}
		if err := c.Bind().Body(&body); err != nil {
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "invalid_json"})
		}
		ev, passed, err := studio.RunEvalInput(c.Params("id"), body.CandidateOutput)
		if err != nil {
			return c.Status(http.StatusNotFound).JSON(fiber.Map{"error": err.Error()})
		}
		return c.JSON(fiber.Map{"eval_input": ev, "passed": passed})
	})

	api.Get("/factories/:id/workers/:worker/revisions", authz.RequireScope(authz.ScopeFactoryRead), func(c fiber.Ctx) error {
		return c.JSON(fiber.Map{"revisions": studio.ListInstructionRevisions(c.Params("id"), c.Params("worker"))})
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
