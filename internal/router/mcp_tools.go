package router

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/factory/definition"
	"github.com/aegis/aegis/internal/factory/workitem"
	"github.com/aegis/aegis/internal/redact"
	"github.com/aegis/aegis/internal/stream"
	"github.com/gofiber/fiber/v3"
)

// MCPTool describes one callable tool. The InputSchema is sent as
// JSON-RPC `tools/list` output verbatim.
type MCPTool struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"inputSchema"`
}

// MCPHandler is the callable backing for a tool.
type MCPHandler func(ctx context.Context, args json.RawMessage) (any, error)

// MCPRegistry holds both visible and hidden tools. Hidden tools are
// registered for in-process use but excluded from the schema emitter
// (per spec S11 — `aegis_approve`, `aegis_delegate`, `aegis_suspend`
// MUST NOT appear in tools/list).
type MCPRegistry struct {
	visible map[string]MCPTool
	hidden  map[string]MCPTool
	handle  map[string]MCPHandler
}

// NewMCPRegistry returns an empty registry ready for tool registration.
func NewMCPRegistry() *MCPRegistry {
	return &MCPRegistry{
		visible: map[string]MCPTool{},
		hidden:  map[string]MCPTool{},
		handle:  map[string]MCPHandler{},
	}
}

// Register adds a tool. When hidden is true the tool is reachable
// via Dispatch but excluded from ToolsList (S11).
func (r *MCPRegistry) Register(tool MCPTool, h MCPHandler, hidden bool) {
	if hidden {
		r.hidden[tool.Name] = tool
	} else {
		r.visible[tool.Name] = tool
	}
	r.handle[tool.Name] = h
}

// ToolsList returns the visible tools in a stable order (sorted by
// name). Hidden tools are deliberately excluded.
func (r *MCPRegistry) ToolsList() []MCPTool {
	out := make([]MCPTool, 0, len(r.visible))
	for _, t := range r.visible {
		out = append(out, t)
	}
	// sort by name to keep determinism
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && out[j-1].Name > out[j].Name; j-- {
			out[j-1], out[j] = out[j], out[j-1]
		}
	}
	return out
}

// Dispatch invokes a named tool by name, looking up both visible and
// hidden handlers.
func (r *MCPRegistry) Dispatch(ctx context.Context, name string, args json.RawMessage) (any, error) {
	h, ok := r.handle[name]
	if !ok {
		return nil, fmt.Errorf("mcp: unknown tool %q", name)
	}
	return h(ctx, args)
}

// HiddenNames returns the names of hidden tools (for the S11 lint).
func (r *MCPRegistry) HiddenNames() []string {
	out := make([]string, 0, len(r.hidden))
	for n := range r.hidden {
		out = append(out, n)
	}
	return out
}

// rawSchema is a small helper to write JSON Schema literals without
// parsing strings at runtime.
func rawSchema(s string) json.RawMessage { return json.RawMessage(s) }

// SchemaJSON is the rendered MCP `tools/list` document — what the
// S11 lint script greps for forbidden names.
func (r *MCPRegistry) SchemaJSON() ([]byte, error) {
	tools := r.ToolsList()
	doc := struct {
		Tools []MCPTool `json:"tools"`
	}{Tools: tools}
	return json.MarshalIndent(doc, "", "  ")
}

// RegisterMCPToolRoutes mounts two endpoints on the supplied Fiber app:
//
//	GET  /mcp/tools      — emits the rendered schema (S11 lint input)
//	POST /mcp/tools/:name — invokes a tool by name; body is JSON args
//
// Both paths are authenticated with the same bearer middleware as /api/v1
// (R1: every non-/healthz surface must be authenticated). The original
// design deferred auth to a "dispatcher layer (Task 7)" that is not wired;
// until it is, allow-listed tools would run unauthenticated, so the gateway
// surface itself requires a bearer token. In-process dispatch (agentctl)
// calls MCPRegistry.Dispatch directly and is unaffected.
//
// RegisterMCPToolRoutes mounts the F6 baseline: the MCP tool surface is
// authenticated but ungated by the permission policy. gatewayd opts into the
// declarative permission policy via RegisterMCPToolRoutesWithPolicy.
func RegisterMCPToolRoutes(app *fiber.App, idp auth.IdentityProvider, reg *MCPRegistry) {
	RegisterMCPToolRoutesWithPolicy(app, idp, reg, nil)
}

// RegisterMCPToolRoutesWithPolicy mounts GET /mcp/tools and
// POST /mcp/tools/:name behind bearer auth + the permission gate (nil gate
// = F6 baseline, still authenticated). deny returns 403, ask returns 202
// with the pending approval id, allow dispatches as before.
func RegisterMCPToolRoutesWithPolicy(app *fiber.App, idp auth.IdentityProvider, reg *MCPRegistry, gate *PolicyGate) {
	app.Get("/mcp/tools", auth.RequireBearerHandler(idp), func(c fiber.Ctx) error {
		b, err := reg.SchemaJSON()
		if err != nil {
			return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
		}
		c.Set("Content-Type", "application/json")
		return c.Send(b)
	})
	app.Post("/mcp/tools/:name", auth.RequireBearerHandler(idp), func(c fiber.Ctx) error {
		name := c.Params("name")
		p, _ := auth.PrincipalFrom(c)
		// F3 fix: attribute the policy gate and tool dispatch to the verified
		// bearer principal, never to caller-supplied workspace_id/principal_id.
		args, ok := sanitizeMCPArgs(c.Body(), p)
		if !ok {
			return c.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "not_found"})
		}
		if MCPAccessCheckHook != nil && !MCPAccessCheckHook(c.Context(), p.ID, name) {
			return c.Status(fiber.StatusForbidden).JSON(fiber.Map{"error": "mcp_access_denied", "tool": name})
		}
		if gate != nil {
			allowed, status, body := gate.Wrap(name, args)
			if !allowed {
				return c.Status(status).JSON(body)
			}
		}
		ctx := auth.WithPrincipal(c.Context(), p)
		out, err := reg.Dispatch(ctx, name, args)
		if err != nil {
			status := fiber.StatusBadRequest
			code := err.Error()
			var ge *definition.GitError
			if errors.As(err, &ge) {
				status = ge.HTTPStatus
				if status == 0 {
					status = fiber.StatusBadGateway
				}
				code = ge.Code
			} else if errors.Is(err, errMCPNotFound) || errors.Is(err, workitem.ErrNotFound) || errors.Is(err, workitem.ErrFactoryNotFound) {
				status = fiber.StatusNotFound
			} else if errors.Is(err, workitem.ErrWorkItemClosed) || errors.Is(err, workitem.ErrWorkItemTerminal) || errors.Is(err, workitem.ErrWorkItemBusy) || errors.Is(err, workitem.ErrGatePending) {
				status = fiber.StatusConflict
			} else if errors.Is(err, workitem.ErrSnapshotMismatch) || errors.Is(err, workitem.ErrUnknownStage) || errors.Is(err, workitem.ErrBlueprintInvalid) || errors.Is(err, workitem.ErrBudgetNotIncrease) {
				status = fiber.StatusUnprocessableEntity
			}
			return c.Status(status).JSON(fiber.Map{"error": code})
		}
		// F17-Δ9 #54: Compact GitHub PR/issue MCP results before context injection.
		if strings.Contains(strings.ToLower(name), "github") {
			if m, ok := out.(map[string]any); ok {
				out = CompactGitHubItem(m)
			}
		}
		// S8 — agent-facing serialization when the consumer is an agent.
		wrapped, err := stream.SendAsAgent(out, true)
		if err != nil {
			return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
		}
		// F17-Δ13 #173 & F17-Δ6 #52: Scrub payment cards and enforce output cap.
		scrubbed := redact.ScrubPaymentCards(string(wrapped))
		capped := CapToolOutput(scrubbed, "Narrow query or paginate output.", ToolOutputMaxChars)
		c.Set("Content-Type", "application/json")
		return c.SendString(capped)
	})
}

// aegisDispatchStub, aegisAwaitStub, etc. are the 8 tool handlers.
// In production each handler fans out to the relevant F2/F4/F6
// subsystem. F6 ships these as stubs that return a JSON-RPC-shaped
// placeholder; production wiring is the calling code's job (Task 6
// hands the registry to internal/agentctl/dispatcher.go).
func aegisDispatchStub(_ context.Context, _ json.RawMessage) (any, error) {
	return map[string]any{"queued": true, "run_id": "run_pending"}, nil
}
func aegisAwaitStub(_ context.Context, _ json.RawMessage) (any, error) {
	return map[string]any{"status": "RUNNING"}, nil
}
func aegisCancelStub(_ context.Context, _ json.RawMessage) (any, error) {
	return map[string]any{"cancelled": true}, nil
}
func aegisGetRunStub(_ context.Context, _ json.RawMessage) (any, error) {
	return map[string]any{"run": nil}, nil
}
func aegisListRunsStub(_ context.Context, _ json.RawMessage) (any, error) {
	return map[string]any{"items": []any{}}, nil
}
func aegisApproveStub(_ context.Context, _ json.RawMessage) (any, error) {
	return map[string]any{"approved": true}, nil
}
func aegisDelegateStub(_ context.Context, _ json.RawMessage) (any, error) {
	return map[string]any{"delegated": true}, nil
}
func aegisSuspendStub(_ context.Context, _ json.RawMessage) (any, error) {
	return map[string]any{"suspended": true}, nil
}

// NewF6MCPRegistry constructs the F6 MCP registry with all 8 tools
// registered (5 visible, 3 hidden). Production call-sites call this
// during gateway boot.
func NewF6MCPRegistry() *MCPRegistry {
	r := NewMCPRegistry()
	r.Register(MCPTool{Name: "aegis_dispatch", Description: "Dispatch a child run",
		InputSchema: rawSchema(`{"type":"object","properties":{"prompt":{"type":"string"}},"required":["prompt"]}`)},
		aegisDispatchStub, false)
	r.Register(MCPTool{Name: "aegis_await", Description: "Long-poll for run completion",
		InputSchema: rawSchema(`{"type":"object","properties":{"run_id":{"type":"string"}},"required":["run_id"]}`)},
		aegisAwaitStub, false)
	r.Register(MCPTool{Name: "aegis_cancel", Description: "Cancel a run",
		InputSchema: rawSchema(`{"type":"object","properties":{"run_id":{"type":"string"}},"required":["run_id"]}`)},
		aegisCancelStub, false)
	r.Register(MCPTool{Name: "aegis_get_run", Description: "Get run summary",
		InputSchema: rawSchema(`{"type":"object","properties":{"run_id":{"type":"string"}},"required":["run_id"]}`)},
		aegisGetRunStub, false)
	r.Register(MCPTool{Name: "aegis_list_runs", Description: "List runs in workspace",
		InputSchema: rawSchema(`{"type":"object","properties":{"workspace_id":{"type":"string"}},"required":["workspace_id"]}`)},
		aegisListRunsStub, false)
	// 3 hidden per S11
	r.Register(MCPTool{Name: "aegis_approve", Description: "Approve a pending approval (admin only)",
		InputSchema: rawSchema(`{"type":"object","properties":{"approval_id":{"type":"string"}},"required":["approval_id"]}`)},
		aegisApproveStub, true)
	r.Register(MCPTool{Name: "aegis_delegate", Description: "Delegate an approval (internal)",
		InputSchema: rawSchema(`{"type":"object","properties":{"approval_id":{"type":"string"},"to":{"type":"string"}},"required":["approval_id","to"]}`)},
		aegisDelegateStub, true)
	r.Register(MCPTool{Name: "aegis_suspend", Description: "Suspend a principal (T6)",
		InputSchema: rawSchema(`{"type":"object","properties":{"principal_id":{"type":"string"}},"required":["principal_id"]}`)},
		aegisSuspendStub, true)
	return r
}
