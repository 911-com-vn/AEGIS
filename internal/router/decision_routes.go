package router

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/gofiber/fiber/v3"

	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/cluster"
	"github.com/aegis/aegis/internal/factory/decisions"
)

// RegisterDecisionRoutes mounts the decision log of a workspace. Entries are
// only added, never changed.
func RegisterDecisionRoutes(api fiber.Router, factories FactoryStore, store *decisions.PostgresStore) {
	if api == nil || factories == nil || store == nil {
		return
	}
	fail := func(c fiber.Ctx, status int, code string) error {
		return c.Status(status).JSON(fiber.Map{"error": code})
	}
	// load answers with an error itself when it returns false.
	load := func(c fiber.Ctx) (string, auth.Principal, bool, error) {
		p, ok := auth.PrincipalFrom(c)
		if !ok {
			return "", p, false, fail(c, http.StatusUnauthorized, "unauthorized")
		}
		ws := strings.Clone(c.Params("ws"))
		if !principalCanAccess(p, ws) {
			return "", p, false, fail(c, http.StatusNotFound, "workspace_not_found")
		}
		return ws, p, true, nil
	}

	api.Get("/workspaces/:ws/decisions", func(c fiber.Ctx) error {
		ws, p, ok, err := load(c)
		if !ok {
			return err
		}
		q := func(name string) string { return strings.Clone(strings.TrimSpace(c.Query(name))) }
		before, err1 := strconv.ParseInt(c.Query("before", "0"), 10, 64)
		limit, err2 := strconv.Atoi(c.Query("limit", "50"))
		if err1 != nil || err2 != nil || len(q("q")) > 200 {
			return fail(c, http.StatusBadRequest, "invalid_query")
		}
		items, more, err := store.List(c.Context(), ws, decisions.Filter{
			FactoryID: q("factory_id"), WorkItemID: q("work_item_id"), MadeByKind: q("made_by_kind"),
			Text: strings.ReplaceAll(strings.ToValidUTF8(q("q"), ""), "\x00", ""), Before: before, Limit: limit,
		})
		if err != nil {
			log.Printf("router: list_decisions: %v", err)
			return fail(c, http.StatusInternalServerError, "internal_error")
		}
		out := fiber.Map{}
		if more {
			out["next_before"] = items[len(items)-1].ID
		}
		out["items"] = slices.DeleteFunc(items, func(e decisions.Thread) bool { return !factoryReadable(p, ws, e.FactoryID) })
		return c.JSON(out)
	})

	api.Post("/workspaces/:ws/decisions", func(c fiber.Ctx) error {
		ws, p, ok, err := load(c)
		if !ok {
			return err
		}
		if p.Kind != auth.KindHuman {
			return fail(c, http.StatusForbidden, "human_required")
		}
		var body struct {
			FactoryID string `json:"factory_id"`
			About     int64  `json:"about"`
			Decision  string `json:"decision"`
			Reasoning string `json:"reasoning"`
			Context   string `json:"context"`
			Outcome   string `json:"outcome"`
			Link      string `json:"link"`
		}
		if err := c.Bind().Body(&body); err != nil || body.About < 0 {
			return fail(c, http.StatusBadRequest, "invalid_body")
		}
		if len(body.Decision) > decisions.MaxDecision || len(body.Link) > decisions.MaxLink ||
			max(len(body.Reasoning), len(body.Context), len(body.Outcome)) > decisions.MaxText {
			return fail(c, http.StatusBadRequest, "too_long")
		}
		if body.Link != "" {
			if u, err := url.Parse(body.Link); err != nil || u.Scheme != "https" || u.Host == "" {
				return fail(c, http.StatusBadRequest, "invalid_link")
			}
		}
		if body.FactoryID != "" {
			if f, err := factories.GetFactory(c.Context(), body.FactoryID); err != nil || f.WorkspaceID != ws {
				return fail(c, http.StatusNotFound, "factory_not_found")
			}
		}
		id, err := store.Add(c.Context(), decisions.Entry{
			WorkspaceID: ws, FactoryID: body.FactoryID, About: body.About, Decision: body.Decision, Reasoning: body.Reasoning,
			Context: body.Context, Outcome: body.Outcome, Link: body.Link, MadeByKind: decisions.Human, MadeBy: p.ID,
		})
		switch {
		case errors.Is(err, decisions.ErrEmpty):
			return fail(c, http.StatusBadRequest, err.Error())
		case errors.Is(err, decisions.ErrAboutNotFound):
			return fail(c, http.StatusNotFound, err.Error())
		case err != nil:
			log.Printf("router: add_decision: %v", err)
			return fail(c, http.StatusInternalServerError, "internal_error")
		}
		return c.Status(http.StatusCreated).JSON(fiber.Map{"id": id})
	})
}

// RegisterDecisionMCPTool lets agents search the decisions of their workspace.
func RegisterDecisionMCPTool(reg *MCPRegistry, store *decisions.PostgresStore, runs cluster.RunStore) {
	if reg == nil || store == nil {
		return
	}
	reg.Register(MCPTool{
		Name:        "aegis_decision_search",
		Description: "Search what was decided earlier in your workspace, by whom and why. Read only",
		InputSchema: rawSchema(`{"type":"object","properties":{` +
			`"query":{"type":"string","description":"Words that must all occur"},` +
			`"workspace_id":{"type":"string","description":"Defaults to your first workspace"},` +
			`"factory_id":{"type":"string"},"limit":{"type":"integer","minimum":1,"maximum":20,"default":10}}}`),
	}, func(ctx context.Context, raw json.RawMessage) (any, error) {
		p, ok := auth.PrincipalFromContext(ctx)
		if !ok || p.ID == "" {
			return nil, errMCPNotFound
		}
		a := struct {
			Query       string `json:"query"`
			WorkspaceID string `json:"workspace_id"`
			FactoryID   string `json:"factory_id"`
			Limit       int    `json:"limit"`
		}{Limit: 10}
		if err := mcpArgs(raw, &a); err != nil {
			return nil, err
		}
		if a.WorkspaceID == "" && len(p.Workspaces) > 0 {
			a.WorkspaceID = p.Workspaces[0]
		}
		if a.WorkspaceID == "" || !p.HasWorkspaceAccess(a.WorkspaceID) {
			return nil, errMCPNotFound
		}
		if len(a.Query) > 200 {
			return nil, mcpFail(fiber.StatusBadRequest, "query is too long")
		}
		if p.RunID != "" {
			if runs == nil {
				return nil, errMCPNotFound
			}
			rec, ok := runs.Record(p.RunID)
			if !ok {
				return nil, errMCPNotFound
			}
			// The runs an agent starts share its budget task.
			if tested, err := store.OfBenchmark(ctx, rec.TaskID); err != nil {
				log.Printf("router: decision search: %v", err)
				return nil, mcpFail(fiber.StatusServiceUnavailable, "decision log unavailable")
			} else if tested {
				return nil, mcpFail(fiber.StatusForbidden, "not available in a benchmark")
			}
		}
		items, _, err := store.List(ctx, a.WorkspaceID, decisions.Filter{
			FactoryID: a.FactoryID, Text: strings.ReplaceAll(a.Query, "\x00", ""), Limit: min(max(a.Limit, 1), 20),
		})
		if err != nil {
			log.Printf("router: decision search: %v", err)
			return nil, mcpFail(fiber.StatusServiceUnavailable, "decision log unavailable")
		}
		return fiber.Map{"items": slices.DeleteFunc(items, func(e decisions.Thread) bool { return !factoryReadable(p, a.WorkspaceID, e.FactoryID) })}, nil
	}, false)
}
