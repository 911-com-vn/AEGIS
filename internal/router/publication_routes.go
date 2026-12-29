package router

import (
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"

	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/authz"
	"github.com/aegis/aegis/internal/factory/definition"
	"github.com/aegis/aegis/internal/factory/intake"
	"github.com/aegis/aegis/internal/factory/lessons"
	"github.com/aegis/aegis/internal/factory/publish"
	"github.com/aegis/aegis/internal/factory/workitem"
)

var githubLogin = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9-]{0,38})$`)

// RegisterPublicationRoutes mounts the pull requests of a factory, and the
// settings that say who may give it work and what it may use.
func RegisterPublicationRoutes(api fiber.Router, factories FactoryStore, store *publish.PostgresStore, learned *lessons.PostgresStore, items intake.Creator, ledger audit.Ledger) {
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

	api.Get("/factories/:id/report", func(c fiber.Ctx) error {
		f, _, ok, err := load(c)
		if !ok {
			return err
		}
		report, err := intake.PostgresStore{PostgresStore: store}.Report(c.Context(), f.ID, time.Now().Add(-24*time.Hour))
		if err != nil {
			return internalErr(c, "factory_report", err)
		}
		return c.JSON(fiber.Map{"report": report, "text": report.Markdown()})
	})

	api.Get("/factories/:id/lessons", func(c fiber.Ctx) error {
		f, _, ok, err := load(c)
		if !ok {
			return err
		}
		all, err := learned.List(c.Context(), f.ID)
		if err != nil {
			return internalErr(c, "list_lessons", err)
		}
		items := make([]fiber.Map, 0, len(all))
		for _, l := range all {
			items = append(items, fiber.Map{"lesson": l, "advice": l.Stats.Advice()})
		}
		return c.JSON(fiber.Map{"items": items})
	})

	// An agent reads what is approved here, so only a person decides.
	api.Put("/factories/:id/lessons/:lesson", func(c fiber.Ctx) error {
		f, p, ok, err := load(c)
		if !ok {
			return err
		}
		if p.Kind != auth.KindHuman || !authz.HasAdminFlag(p) {
			return c.Status(http.StatusForbidden).JSON(fiber.Map{"error": "admin_required"})
		}
		var body struct {
			State  string `json:"state"`
			Lesson string `json:"lesson"`
		}
		if err := c.Bind().Body(&body); err != nil || (body.State != lessons.Active && body.State != lessons.Retired) || len(body.Lesson) > 2000 {
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "invalid_body"})
		}
		id := strings.Clone(c.Params("lesson"))
		if err := learned.Decide(c.Context(), f.ID, id, body.State, strings.TrimSpace(body.Lesson), p.ID); errors.Is(err, lessons.ErrNotFound) {
			return c.Status(http.StatusNotFound).JSON(fiber.Map{"error": "lesson_not_found"})
		} else if err != nil {
			return internalErr(c, "decide_lesson", err)
		}
		if ledger != nil {
			_, _ = ledger.Append(c.Context(), audit.Event{
				WorkspaceID: f.WorkspaceID, TaskID: "fac:" + f.ID, PrincipalID: p.ID,
				Action: "factory.lesson." + body.State, Outcome: "ok", Command: "lesson=" + id,
			})
		}
		return c.JSON(fiber.Map{"id": id, "state": body.State})
	})

	// A lesson that proved itself belongs in the repository, where every agent
	// and every person finds it. That is a change like any other.
	api.Post("/factories/:id/lessons/:lesson/promote", func(c fiber.Ctx) error {
		f, p, ok, err := load(c)
		if !ok {
			return err
		}
		if p.Kind != auth.KindHuman || !authz.HasAdminFlag(p) {
			return c.Status(http.StatusForbidden).JSON(fiber.Map{"error": "admin_required"})
		}
		all, err := learned.List(c.Context(), f.ID)
		if err != nil {
			return internalErr(c, "list_lessons", err)
		}
		i := slices.IndexFunc(all, func(l lessons.Lesson) bool { return l.ID == c.Params("lesson") && l.State == lessons.Active })
		if i < 0 {
			return c.Status(http.StatusNotFound).JSON(fiber.Map{"error": "active_lesson_not_found"})
		}
		snap, err := factories.Snapshot(c.Context(), f.DefinitionID)
		if err != nil {
			return internalErr(c, "factory_snapshot", err)
		}
		if _, stages := intake.OfSnapshot(snap); !slices.Contains(stages, "tidy") {
			return c.Status(http.StatusConflict).JSON(fiber.Map{"error": "factory_has_no_tidy_stage"})
		}
		wi, _, err := items.Create(c.Context(), workitem.CreateInput{
			FactoryID: f.ID, WorkspaceID: f.WorkspaceID, Source: "automation", CreatedBy: p.ID, ActorType: "human", StartStage: "tidy",
			Title: "docs: write down a lesson", IdempotencyKey: "lesson:" + all[i].ID,
			Body: "Add this lesson to docs/lessons.md, one paragraph under a fitting heading. Create the file if it does not exist, and change nothing else. " +
				"If the file says it already, change nothing.\n\nLesson: " + all[i].Text + "\nEvidence: " + all[i].EvidenceURL,
		})
		if err != nil {
			return internalErr(c, "promote_lesson", err)
		}
		return c.Status(http.StatusAccepted).JSON(fiber.Map{"work_item_id": wi.ID})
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
		if body.Acceptance != nil {
			if err := body.Acceptance.Check(time.Now()); err != nil {
				return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": err.Error()})
			}
		}
		if err := store.SaveSettings(c.Context(), f.ID, f.WorkspaceID, p.ID, body); err != nil {
			return internalErr(c, "save_autonomy_settings", err)
		}
		saved, err := store.Settings(c.Context(), f.ID)
		if err != nil {
			return internalErr(c, "autonomy_settings", err)
		}
		if ledger != nil {
			command := "assigners=" + strings.Join(body.Assigners, ",") + "; reviewers=" + strings.Join(body.Reviewers, ",")
			if body.Acceptance != nil {
				policy, _ := json.Marshal(saved.Acceptance)
				command += "; acceptance=" + string(policy)
			}
			_, _ = ledger.Append(c.Context(), audit.Event{
				WorkspaceID: f.WorkspaceID, TaskID: "fac:" + f.ID, PrincipalID: p.ID,
				Action: "factory.autonomy.updated", Outcome: "ok", Command: command,
			})
		}
		return c.JSON(fiber.Map{"settings": saved})
	})

	proposals := intake.PostgresStore{PostgresStore: store}
	api.Get("/factories/:id/proposals", func(c fiber.Ctx) error {
		f, _, ok, err := load(c)
		if !ok {
			return err
		}
		items, err := proposals.Proposals(c.Context(), f.ID, false)
		if err != nil {
			return internalErr(c, "list_proposals", err)
		}
		return c.JSON(fiber.Map{"items": items})
	})

	// What is accepted here starts an agent, so only a person decides.
	api.Put("/factories/:id/proposals/:proposal", func(c fiber.Ctx) error {
		f, p, ok, err := load(c)
		if !ok {
			return err
		}
		if p.Kind != auth.KindHuman || !authz.HasAdminFlag(p) {
			return c.Status(http.StatusForbidden).JSON(fiber.Map{"error": "admin_required"})
		}
		var body struct {
			State  string `json:"state"`
			Reason string `json:"reason"`
		}
		if err := c.Bind().Body(&body); err != nil || (body.State != intake.Accepted && body.State != intake.Refused) || len(body.Reason) > 2000 {
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "invalid_body"})
		}
		if body.Reason = strings.TrimSpace(body.Reason); body.State == intake.Refused && body.Reason == "" {
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "reason_required"})
		}
		got, err := proposals.Decide(c.Context(), f.ID, strings.Clone(c.Params("proposal")), body.State == intake.Accepted, p.ID, body.Reason, items)
		var known factoryHTTPError
		switch {
		case errors.Is(err, intake.ErrProposalNotFound):
			return c.Status(http.StatusNotFound).JSON(fiber.Map{"error": "proposal_not_found"})
		case errors.Is(err, intake.ErrProposalDecided):
			return c.Status(http.StatusConflict).JSON(fiber.Map{"error": "proposal_already_decided"})
		case err != nil && errors.As(wiError(err), &known):
			return c.Status(known.status).JSON(fiber.Map{"error": known.code})
		case err != nil:
			return internalErr(c, "decide_proposal", err)
		}
		if ledger != nil {
			_, _ = ledger.Append(c.Context(), audit.Event{
				WorkspaceID: f.WorkspaceID, TaskID: "fac:" + f.ID, PrincipalID: p.ID,
				Action: "factory.proposal." + got.State, Outcome: "ok",
				Command: "proposal=" + got.ID + "; work_item=" + got.WorkItemID + "; reason=" + body.Reason,
			})
		}
		return c.JSON(got)
	})
}
