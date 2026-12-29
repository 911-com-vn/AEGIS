package router

import (
	"context"
	"encoding/json"
	"slices"
	"strings"

	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/authz"
	"github.com/gofiber/fiber/v3"
)

// serviceAccountRoutes is all that a service account can call under /api/v1,
// and the scope it needs. A route that is not here is closed to it, so a new
// route is too until someone decides otherwise. "" needs no scope.
var serviceAccountRoutes = map[string]string{
	"GET /me":          "",
	"GET /server_info": "",

	"GET /factories":                           authz.ScopeFactoryRead,
	"GET /factories/:id":                       authz.ScopeFactoryRead,
	"GET /factories/:id/definitions":           authz.ScopeFactoryRead,
	"POST /factories/:id/definitions/validate": authz.ScopeFactoryRead,
	"GET /factories/:id/digest":                authz.ScopeFactoryRead,
	"GET /factories/:id/metrics":               authz.ScopeFactoryRead,
	"GET /factories/:id/report":                authz.ScopeFactoryRead,
	"GET /factories/:id/publications":          authz.ScopeFactoryRead,
	"GET /factories/:id/automations":           authz.ScopeFactoryRead,
	"GET /factories/:id/work-items":            authz.ScopeWorkItemRead,
	"POST /factories/:id/work-items":           authz.ScopeWorkItemWrite,
	"GET /factories/:id/artifacts":             authz.ScopeWorkItemRead,
	"GET /work-items/:id":                      authz.ScopeWorkItemRead,
	"GET /work-items/:id/events":               authz.ScopeWorkItemRead,
	"GET /work-items/:id/messages":             authz.ScopeWorkItemRead,
	"GET /work-items/:id/dependencies":         authz.ScopeWorkItemRead,
	"POST /work-items/:id/followups":           authz.ScopeWorkItemWrite,
	"POST /work-items/:id/cancel":              authz.ScopeWorkItemWrite,
	"GET /artifacts/:id":                       authz.ScopeWorkItemRead,
	"GET /artifacts/:id/content":               authz.ScopeWorkItemRead,

	"GET /runs":            authz.ScopeRunRead,
	"GET /runs/search":     authz.ScopeRunRead,
	"GET /runs/:id":        authz.ScopeRunRead,
	"GET /runs/:id/events": authz.ScopeRunRead,
	"POST /runs/:id/await": authz.ScopeRunRead,
	"GET /tasks/:id":       authz.ScopeRunRead,
	"POST /runs":           authz.ScopeRunWrite,
}

// serviceAccountTools is the same for the MCP tools. Stopping a run is only
// here: the tool, unlike the route, limits a machine to the runs it started.
var serviceAccountTools = map[string]string{
	"aegis_factory_list":        authz.ScopeFactoryRead,
	"aegis_factory_validate":    authz.ScopeFactoryRead,
	"aegis_factory_metrics":     authz.ScopeFactoryRead,
	"aegis_improvement_list":    authz.ScopeFactoryRead,
	"aegis_work_item_get":       authz.ScopeWorkItemRead,
	"aegis_work_item_create":    authz.ScopeWorkItemWrite,
	"aegis_work_item_followup":  authz.ScopeWorkItemWrite,
	"aegis_work_item_hand_back": authz.ScopeWorkItemWrite,
	"aegis_get_run":             authz.ScopeRunRead,
	"aegis_list_runs":           authz.ScopeRunRead,
	"aegis_await":               authz.ScopeRunRead,
	"aegis_dispatch":            authz.ScopeRunWrite,
	"aegis_cancel":              authz.ScopeRunWrite,
	"aegis_ws_table_list":       authz.ScopeDataRead,
	"aegis_ws_record_query":     authz.ScopeDataRead,
	"aegis_ws_record_upsert":    authz.ScopeDataWrite,
	"aegis_docs_tree":           authz.ScopeDataRead,
	"aegis_docs_search":         authz.ScopeDataRead,
	"aegis_docs_read":           authz.ScopeDataRead,
	"aegis_files_list":          authz.ScopeDataRead,
	"aegis_files_read":          authz.ScopeDataRead,
	"aegis_files_write":         authz.ScopeDataWrite,
	"aegis_ops_query":           authz.ScopeDataRead,
	"aegis_kb_list":             authz.ScopeDataRead,
	"aegis_kb_search":           authz.ScopeDataRead,
	"aegis_kb_grep":             authz.ScopeDataRead,
	"aegis_kb_read_document":    authz.ScopeDataRead,
	"aegis_kb_read_chunk":       authz.ScopeDataRead,
	"aegis_kb_get_outline":      authz.ScopeDataRead,
	"aegis_kb_list_files":       authz.ScopeDataRead,
	"aegis_kb_get_metadata":     authz.ScopeDataRead,
	"aegis_kb_recent":           authz.ScopeDataRead,
	"aegis_kb_tidy_findings":    authz.ScopeDataRead,
	"aegis_kb_health":           authz.ScopeDataRead,
}

// runOnlyTools reach nothing but the run that calls them, its work item and
// what its prompt draws on. An agent in a run that an account started needs no
// scope for them; outside a run they are closed to accounts.
var runOnlyTools = []string{
	"aegis_read_result", "aegis_search_result", "aegis_search_history",
	"aegis_playbook_read", "aegis_playbook_propose", "aegis_decision_search",
	"aegis_docs_tree", "aegis_docs_search", "aegis_docs_read",
	"aegis_files_list", "aegis_files_read", "aegis_files_write",
}

func runOnlyTool(p auth.Principal, tool string) bool {
	return p.RunID != "" && slices.Contains(runOnlyTools, tool) &&
		// Decisions are searched in the whole workspace.
		(tool != "aegis_decision_search" || p.FactoryID == "")
}

// WorkItemFactoryHook returns the factory of a work item. Without it an account
// of one factory reaches no work item.
var WorkItemFactoryHook func(ctx context.Context, workItemID string) (string, error)

// requireServiceAccountScope closes /api/v1 to service accounts except for
// serviceAccountRoutes. Everyone else passes.
func requireServiceAccountScope(c fiber.Ctx) error {
	p, ok := auth.PrincipalFrom(c)
	if !ok || p.ServiceAccountID == "" {
		return c.Next()
	}
	path := strings.Split(strings.Trim(strings.TrimPrefix(c.Path(), APIPrefix), "/"), "/")
	scope, id, found := serviceAccountRoute(c.Method(), path)
	if !found || (scope != "" && !slices.Contains(p.Flags, scope)) {
		return c.Status(fiber.StatusForbidden).JSON(fiber.Map{"error": "scope_denied", "required": scope})
	}
	if p.FactoryID != "" && scope != "" {
		var factoryID string
		switch path[0] {
		case "factories":
			factoryID = id
		case "work-items":
			var err error
			if factoryID, err = workItemFactory(c.Context(), id); err != nil {
				return c.Status(fiber.StatusServiceUnavailable).JSON(fiber.Map{"error": "unavailable"})
			}
		}
		if factoryID != p.FactoryID {
			return c.Status(fiber.StatusForbidden).JSON(fiber.Map{"error": "other_factory"})
		}
	}
	return c.Next()
}

func workItemFactory(ctx context.Context, id string) (string, error) {
	if WorkItemFactoryHook == nil || id == "" {
		return "", nil
	}
	return WorkItemFactoryHook(ctx, id)
}

// serviceAccountRoute finds the entry of a path and the value of its :id.
func serviceAccountRoute(method string, path []string) (scope, id string, found bool) {
	if method == fiber.MethodHead {
		method = fiber.MethodGet
	}
	if scope, found = serviceAccountRoutes[method+" /"+strings.Join(path, "/")]; found {
		return scope, "", true
	}
	if len(path) < 2 || path[1] == "" {
		return "", "", false
	}
	id = path[1]
	pattern := append([]string{path[0], ":id"}, path[2:]...)
	scope, found = serviceAccountRoutes[method+" /"+strings.Join(pattern, "/")]
	return scope, id, found
}

// serviceAccountMayUseTool is requireServiceAccountScope for an MCP tool.
func serviceAccountMayUseTool(ctx context.Context, p auth.Principal, tool string, args []byte) (bool, error) {
	if p.ServiceAccountID == "" {
		return true, nil
	}
	if runOnlyTool(p, tool) {
		return true, nil
	}
	scope := serviceAccountTools[tool]
	if scope == "" || !slices.Contains(p.Flags, scope) {
		return false, nil
	}
	if p.FactoryID == "" {
		return true, nil
	}
	var on struct {
		FactoryID  string `json:"factory_id"`
		WorkItemID string `json:"work_item_id"`
	}
	if err := json.Unmarshal(args, &on); err != nil {
		return false, nil
	}
	if on.WorkItemID != "" {
		factoryID, err := workItemFactory(ctx, on.WorkItemID)
		return factoryID == p.FactoryID && (on.FactoryID == "" || on.FactoryID == p.FactoryID), err
	}
	return on.FactoryID == p.FactoryID, nil
}

// serviceAccountToolsOf leaves out the tools that p could not call.
func serviceAccountToolsOf(p auth.Principal, tools []MCPTool) []MCPTool {
	if p.ServiceAccountID == "" {
		return tools
	}
	return slices.DeleteFunc(slices.Clone(tools), func(t MCPTool) bool {
		scope := serviceAccountTools[t.Name]
		return !runOnlyTool(p, t.Name) && (scope == "" || !slices.Contains(p.Flags, scope))
	})
}
