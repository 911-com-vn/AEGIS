package router

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/gofiber/fiber/v3"

	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/opsrunner"
)

// OpsRunnerDeps backs AG-23 enterprise business context provider routes & MCP tools.
type OpsRunnerDeps struct {
	Registry *opsrunner.ProviderRegistry
}

func opsRunnerError(err error) (int, fiber.Map) {
	switch {
	case errors.Is(err, opsrunner.ErrContextNotFound):
		return http.StatusNotFound, fiber.Map{"error": err.Error()}
	case errors.Is(err, opsrunner.ErrContextUnauthorized), errors.Is(err, opsrunner.ErrContextReadOnly):
		return http.StatusForbidden, fiber.Map{"error": err.Error()}
	case errors.Is(err, opsrunner.ErrContextTimeout):
		return http.StatusGatewayTimeout, fiber.Map{"error": err.Error()}
	case errors.Is(err, opsrunner.ErrContextInvalidQuery):
		return http.StatusBadRequest, fiber.Map{"error": err.Error()}
	default:
		return http.StatusInternalServerError, fiber.Map{"error": "internal_error"}
	}
}

// RegisterOpsRunnerRoutes mounts AG-23 read-only business data provider endpoints:
//   - GET  /api/v1/workspaces/:ws/ops/providers
//   - POST /api/v1/workspaces/:ws/ops/query
func RegisterOpsRunnerRoutes(api fiber.Router, d OpsRunnerDeps) {
	if api == nil || d.Registry == nil {
		return
	}
	const base = "/workspaces/:ws/ops"

	api.Get(base+"/providers", func(c fiber.Ctx) error {
		p, ok := auth.PrincipalFrom(c)
		if !ok {
			return c.Status(http.StatusUnauthorized).JSON(fiber.Map{"error": "unauthorized"})
		}
		ws := strings.Clone(strings.TrimSpace(c.Params("ws")))
		if ws == "" || !principalCanAccess(p, ws) {
			return c.Status(http.StatusNotFound).JSON(fiber.Map{"error": "workspace_not_found"})
		}
		specs := d.Registry.Specs()
		items := make([]fiber.Map, 0, len(specs))
		for _, s := range specs {
			items = append(items, fiber.Map{
				"id":         s.ID,
				"name":       s.Name,
				"mode":       s.Mode,
				"read":       s.Read,
				"write":      s.Write,
				"timeout_ms": s.QueryTimeout.Milliseconds(),
			})
		}
		return c.JSON(fiber.Map{"providers": items})
	})

	api.Post(base+"/query", func(c fiber.Ctx) error {
		p, ok := auth.PrincipalFrom(c)
		if !ok {
			return c.Status(http.StatusUnauthorized).JSON(fiber.Map{"error": "unauthorized"})
		}
		ws := strings.Clone(strings.TrimSpace(c.Params("ws")))
		if ws == "" || !principalCanAccess(p, ws) {
			return c.Status(http.StatusNotFound).JSON(fiber.Map{"error": "workspace_not_found"})
		}
		c.Locals("audit.workspace_id", ws)

		var body struct {
			Provider string         `json:"provider"`
			Question string         `json:"question"`
			Table    string         `json:"table"`
			Search   string         `json:"search"`
			Filter   map[string]any `json:"filter"`
			Limit    int            `json:"limit"`
			Params   map[string]any `json:"params"`
		}
		if err := c.Bind().Body(&body); err != nil {
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "invalid_body"})
		}
		provider := strings.TrimSpace(body.Provider)
		if provider == "" {
			provider = opsrunner.DefaultFinanceProviderID
		}
		params := make(map[string]any, len(body.Params)+4)
		for k, v := range body.Params {
			params[k] = v
		}
		if body.Table != "" {
			params["table"] = body.Table
		}
		if body.Search != "" {
			params["search"] = body.Search
		}
		if body.Filter != nil {
			params["filter"] = body.Filter
		}
		if body.Limit > 0 {
			params["limit"] = body.Limit
		}

		ans, err := d.Registry.Query(c.Context(), provider, opsrunner.QueryRequest{
			WorkspaceID: ws,
			PrincipalID: p.ID,
			RunID:       p.RunID,
			Question:    body.Question,
			Params:      params,
		})
		if err != nil {
			st, m := opsRunnerError(err)
			return c.Status(st).JSON(m)
		}
		return c.JSON(fiber.Map{"answer": ans})
	})
}

// RegisterOpsRunnerMCPTools exposes the AG-23 read-only business context query tool.
// Caller identity is ALWAYS derived from the verified request principal.
func RegisterOpsRunnerMCPTools(reg *MCPRegistry, d OpsRunnerDeps) {
	if reg == nil || d.Registry == nil {
		return
	}
	reg.Register(MCPTool{
		Name:        "aegis_ops_query",
		Description: "Query a read-only enterprise business data source (default: finance_records) scoped to the caller's verified workspace and department RBAC, with timeout and mandatory audit logging.",
		InputSchema: rawSchema(`{"type":"object","properties":{"workspace_id":{"type":"string"},"provider":{"type":"string","default":"finance_records"},"table":{"type":"string"},"question":{"type":"string"},"search":{"type":"string"},"filter":{"type":"object"},"limit":{"type":"integer","minimum":1,"maximum":100}}}`),
	}, func(ctx context.Context, raw json.RawMessage) (any, error) {
		p, ok := auth.PrincipalFromContext(ctx)
		if !ok || p.ID == "" {
			return nil, errMCPNotFound
		}
		var a struct {
			WorkspaceID string         `json:"workspace_id"`
			Provider    string         `json:"provider"`
			Table       string         `json:"table"`
			Question    string         `json:"question"`
			Search      string         `json:"search"`
			Filter      map[string]any `json:"filter"`
			Limit       int            `json:"limit"`
		}
		if err := mcpArgs(raw, &a); err != nil {
			return nil, err
		}
		ws := strings.TrimSpace(a.WorkspaceID)
		if ws == "" && len(p.Workspaces) > 0 {
			ws = p.Workspaces[0]
		}
		if ws == "" || !principalCanAccess(p, ws) {
			return nil, errMCPNotFound
		}
		provider := strings.TrimSpace(a.Provider)
		if provider == "" {
			provider = opsrunner.DefaultFinanceProviderID
		}
		params := map[string]any{}
		if a.Table != "" {
			params["table"] = a.Table
		}
		if a.Search != "" {
			params["search"] = a.Search
		}
		if a.Filter != nil {
			params["filter"] = a.Filter
		}
		if a.Limit > 0 {
			params["limit"] = a.Limit
		}
		ans, err := d.Registry.Query(ctx, provider, opsrunner.QueryRequest{
			WorkspaceID: ws,
			PrincipalID: p.ID,
			RunID:       p.RunID,
			Question:    a.Question,
			Params:      params,
		})
		if err != nil {
			st, body := opsRunnerError(err)
			return nil, &mcpToolError{status: st, body: body}
		}
		return fiber.Map{"answer": ans}, nil
	}, false)
}
