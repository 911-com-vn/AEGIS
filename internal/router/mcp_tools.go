package router

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/factory/definition"
	"github.com/aegis/aegis/internal/factory/eval"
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

// MCPRegistry holds both visible and hidden tools. Hiding only leaves a tool
// out of tools/list: callers can still invoke it by name. A tool agents must
// not use (S11: approve, delegate, suspend) must not be registered at all.
type MCPRegistry struct {
	visible map[string]MCPTool
	hidden  map[string]MCPTool
	handle  map[string]MCPHandler
	// bounded tools keep their own output short; it is never cut or stored.
	bounded map[string]bool
	results ToolResultDeps
}

// NewMCPRegistry returns an empty registry ready for tool registration.
func NewMCPRegistry() *MCPRegistry {
	return &MCPRegistry{
		visible: map[string]MCPTool{},
		hidden:  map[string]MCPTool{},
		handle:  map[string]MCPHandler{},
		bounded: map[string]bool{},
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
// The surface is authenticated but NOT gated by the permission policy. The
// gateway uses RegisterMCPToolRoutesWithPolicy.
func RegisterMCPToolRoutes(app *fiber.App, idp auth.IdentityProvider, reg *MCPRegistry) {
	RegisterMCPToolRoutesWithPolicy(app, idp, reg, nil)
}

// RegisterMCPToolRoutesWithPolicy mounts GET /mcp/tools,
// POST /mcp/tools/:name and the MCP protocol endpoint POST /mcp behind bearer auth + the permission gate (nil gate
// = F6 baseline, still authenticated). deny returns 403, ask returns 202
// with the pending approval id, allow dispatches as before.
func RegisterMCPToolRoutesWithPolicy(app *fiber.App, idp auth.IdentityProvider, reg *MCPRegistry, gate *PolicyGate) {
	var allowedHosts []string
	if raw := strings.TrimSpace(os.Getenv("AEGIS_MCP_ALLOWED_HOSTS")); raw != "" {
		for _, h := range strings.Split(raw, ",") {
			if t := strings.TrimSpace(h); t != "" {
				allowedHosts = append(allowedHosts, t)
			}
		}
	}
	hostGuard := MCPHostGuardMiddleware(allowedHosts)
	app.Post("/mcp", hostGuard, auth.RequireBearerHandler(idp), mcpRPCHandler(reg, gate))
	app.Get("/mcp/tools", hostGuard, auth.RequireBearerHandler(idp), func(c fiber.Ctx) error {
		b, err := reg.SchemaJSON()
		if err != nil {
			return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
		}
		c.Set("Content-Type", "application/json")
		return c.Send(b)
	})
	app.Post("/mcp/tools/:name", hostGuard, auth.RequireBearerHandler(idp), func(c fiber.Ctx) error {
		p, _ := auth.PrincipalFrom(c)
		status, body := callMCPTool(c, p, reg, gate, c.Params("name"), c.Body(), c.Get(ApprovalIDHeader))
		if text, ok := body.(string); ok {
			c.Set("Content-Type", "application/json")
			return c.Status(status).SendString(text)
		}
		return c.Status(status).JSON(body)
	})
}

// callMCPTool checks and runs one tool call for the verified principal p. The
// body is the tool's serialized output (a string) or, when the call did not
// run, a value to send as JSON.
func callMCPTool(c fiber.Ctx, p auth.Principal, reg *MCPRegistry, gate *PolicyGate, name string, raw []byte, approvalID string) (int, any) {
	// F3 fix: attribute the policy gate and tool dispatch to the verified
	// bearer principal, never to caller-supplied workspace_id/principal_id.
	args, ok := sanitizeMCPArgs(raw, p)
	if !ok {
		return fiber.StatusNotFound, fiber.Map{"error": "not_found"}
	}
	if ok, err := serviceAccountMayUseTool(c.Context(), p, name, args); err != nil {
		return fiber.StatusServiceUnavailable, fiber.Map{"error": "unavailable"}
	} else if !ok {
		return fiber.StatusForbidden, fiber.Map{"error": "scope_denied", "tool": name, "required": serviceAccountTools[name]}
	}
	if denied, err := policyDeniesTool(c.Context(), p, readOnlyTool(name), args); err != nil {
		return fiber.StatusServiceUnavailable, fiber.Map{"error": "unavailable"}
	} else if denied {
		return fiber.StatusNotFound, fiber.Map{"error": "not_found"}
	}
	// An agent inside a run has no more access than whoever started it.
	if MCPAccessCheckHook != nil && (!MCPAccessCheckHook(c.Context(), p.ID, name) ||
		(p.InitiatedBy != "" && p.InitiatedBy != p.ID && !MCPAccessCheckHook(c.Context(), p.InitiatedBy, name))) {
		return fiber.StatusForbidden, fiber.Map{"error": "mcp_access_denied", "tool": name}
	}
	if gate != nil {
		if allowed, status, body := gate.Wrap(c.Context(), p, name, args, approvalID); !allowed {
			return status, body
		}
	}
	// A waiting tool ends when the server shuts down. c.Context() alone is
	// never cancelled.
	toolCtx, cancel := context.WithCancel(c.Context())
	defer cancel()
	defer context.AfterFunc(c.RequestCtx(), cancel)()
	out, err := dispatchTool(auth.WithPrincipal(toolCtx, p), p, reg, name, args)
	if err != nil {
		return mcpErrorResponse(err)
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
		return fiber.StatusInternalServerError, fiber.Map{"error": err.Error()}
	}
	// F17-Δ13 #173 & F17-Δ6 #52: Scrub payment cards and enforce output cap.
	scrubbed := redact.ScrubPaymentCards(string(wrapped))
	if reg.bounded[name] {
		return fiber.StatusOK, scrubbed
	}
	return fiber.StatusOK, reg.shorten(toolCtx, p, name, args, scrubbed)
}

func mcpErrorResponse(err error) (int, any) {
	var te *mcpToolError
	if errors.As(err, &te) {
		return te.status, te.body
	}
	status, code := fiber.StatusBadRequest, err.Error()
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
	return status, fiber.Map{"error": code}
}

// NewF6MCPRegistry returns a registry with the core run tools (mcp_runs.go).
func NewF6MCPRegistry(tools RunTools) *MCPRegistry {
	r := NewMCPRegistry()
	RegisterRunMCPTools(r, tools)
	return r
}

// BenchmarkHarnessHook returns the mocks and faults of the run of a benchmark
// trial, and nil for every other run.
var BenchmarkHarnessHook func(ctx context.Context, runID string) (*eval.TaskEvalHarness, error)

// dispatchTool runs a tool, or what a benchmark task puts in its place (AG-20).
func dispatchTool(ctx context.Context, p auth.Principal, reg *MCPRegistry, name string, args json.RawMessage) (any, error) {
	if p.RunID == "" || BenchmarkHarnessHook == nil {
		return reg.Dispatch(ctx, name, args)
	}
	h, err := BenchmarkHarnessHook(ctx, p.RunID)
	if err != nil {
		// A trial must not measure the real tool by accident.
		return nil, mcpFail(fiber.StatusServiceUnavailable, "unavailable")
	}
	if !h.HasChaos() {
		return reg.Dispatch(ctx, name, args)
	}
	out, err := eval.NewMockToolRuntime(*h, func(ctx context.Context, _ string, _ any) (any, error) {
		return reg.Dispatch(ctx, name, args)
	}).Call(ctx, name, args)
	if err != nil && (errors.Is(err, eval.ErrSearchUnavailable) || errors.Is(err, eval.ErrInjectedMCPFailure) ||
		errors.Is(err, eval.ErrUnmockedToolCall) || errors.Is(err, context.DeadlineExceeded) || h.MockTools[name].Error != "") {
		return nil, mcpFail(fiber.StatusServiceUnavailable, err.Error())
	}
	return out, err
}
