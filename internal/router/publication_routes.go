package router

import (
	"log"
	"net/http"
	"regexp"
	"slices"
	"strings"

	"github.com/gofiber/fiber/v3"

	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/authz"
	"github.com/aegis/aegis/internal/factory/definition"
	"github.com/aegis/aegis/internal/factory/publish"
)

var githubLogin = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9-]{0,38})$`)

// RegisterPublicationRoutes mounts the pull requests of a factory, and the
// settings that say who may give it work and what it may use.
func RegisterPublicationRoutes(api fiber.Router, factories FactoryStore, store *publish.PostgresStore, ledger audit.Ledger) {
	if api == nil || factories == nil || store == nil {
		return
	}
	internalErr := func(c fiber.Ctx, op string, err error) error {
		log.Printf("router: %s: %v", op, err)
		return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": "internal_error"})
	}
	// load answers with an error itself when it returns false.
	load := func(c fiber.Ctx) (definition.Factory, auth.Principal, bool, error) {
		p, ok := auth.PrincipalFrom(c)
		if !ok {
			return definition.Factory{}, p, false, c.Status(http.StatusUnauthorized).JSON(fiber.Map{"error": "unauthorized"})
		}
		f, err := factories.GetFactory(c.Context(), strings.Clone(c.Params("id")))
		if err != nil || (!authz.HasAdminFlag(p) && !p.HasWorkspaceAccess(f.WorkspaceID)) {
			return f, p, false, c.Status(http.StatusNotFound).JSON(fiber.Map{"error": "factory_not_found"})
		}
		return f, p, true, nil
	}

	api.Get("/factories/:id/publications", func(c fiber.Ctx) error {
		f, _, ok, err := load(c)
		if !ok {
			return err
		}
		items, err := store.List(c.Context(), f.ID, 50)
		if err != nil {
			return internalErr(c, "list_publications", err)
		}
		return c.JSON(fiber.Map{"items": items})
	})

	api.Get("/factories/:id/autonomy", func(c fiber.Ctx) error {
		f, _, ok, err := load(c)
		if !ok {
			return err
		}
		settings, err := store.Settings(c.Context(), f.ID)
		if err != nil {
			return internalErr(c, "autonomy_settings", err)
		}
		spent, err := store.SpentTodayUSD(c.Context(), f.ID)
		if err != nil {
			return internalErr(c, "autonomy_spend", err)
		}
		return c.JSON(fiber.Map{"settings": settings, "spent_today_usd": spent})
	})

	api.Put("/factories/:id/autonomy", func(c fiber.Ctx) error {
		f, p, ok, err := load(c)
		if !ok {
			return err
		}
		// Whoever sets this decides whose words an agent acts on.
		if p.Kind != auth.KindHuman || !authz.HasAdminFlag(p) {
			return c.Status(http.StatusForbidden).JSON(fiber.Map{"error": "admin_required"})
		}
		var body publish.Settings
		if err := c.Bind().Body(&body); err != nil {
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "invalid_body"})
		}
		for _, list := range []*[]string{&body.Assigners, &body.Reviewers} {
			clean := []string{}
			for _, login := range *list {
				login = strings.TrimPrefix(strings.TrimSpace(login), "@")
				if !githubLogin.MatchString(login) {
					return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "invalid_github_login", "login": login})
				}
				if !slices.ContainsFunc(clean, func(s string) bool { return strings.EqualFold(s, login) }) {
					clean = append(clean, login)
				}
			}
			if *list = clean; len(clean) > 100 {
				return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "too_many_logins"})
			}
		}
		if body.MaxOpenPRs == 0 {
			body.MaxOpenPRs = 5
		}
		if body.MaxOpenPRs < 1 || body.MaxOpenPRs > 50 || !(body.DailyLimitUSD >= 0 && body.DailyLimitUSD <= 100_000) {
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "out_of_range"})
		}
		if err := store.SaveSettings(c.Context(), f.ID, f.WorkspaceID, p.ID, body); err != nil {
			return internalErr(c, "save_autonomy_settings", err)
		}
		if ledger != nil {
			_, _ = ledger.Append(c.Context(), audit.Event{
				WorkspaceID: f.WorkspaceID, TaskID: "fac:" + f.ID, PrincipalID: p.ID,
				Action: "factory.autonomy.updated", Outcome: "ok",
				Command: "assigners=" + strings.Join(body.Assigners, ",") + "; reviewers=" + strings.Join(body.Reviewers, ","),
			})
		}
		return c.JSON(fiber.Map{"settings": body})
	})
}
