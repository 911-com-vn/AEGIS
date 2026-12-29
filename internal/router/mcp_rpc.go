package router

import (
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/aegis/aegis/internal/approval"
	"github.com/aegis/aegis/internal/auth"
	"github.com/gofiber/fiber/v3"
)

// mcpRPCAwaitMax is the longest aegis_await over the MCP protocol. Clients give
// up on a silent HTTP response after about five minutes; the agent can call
// again.
const mcpRPCAwaitMax = 4 * time.Minute

// mcpProtocolVersions are the revisions this endpoint answers alike, newest
// first.
var mcpProtocolVersions = []string{"2025-11-25", "2025-06-18", "2025-03-26"}

// JSON-RPC 2.0 error codes.
const (
	rpcParseError     = -32700
	rpcInvalidRequest = -32600
	rpcNoMethod       = -32601
	rpcInvalidParams  = -32602
)

// mcpRPCHandler is the MCP protocol endpoint (Streamable HTTP, one JSON answer
// per request, no server events). Every call goes through callMCPTool, so the
// rules are those of POST /mcp/tools/:name.
func mcpRPCHandler(reg *MCPRegistry, gate *PolicyGate) fiber.Handler {
	return func(c fiber.Ctx) error {
		var req struct {
			JSONRPC string          `json:"jsonrpc"`
			ID      json.RawMessage `json:"id"`
			Method  string          `json:"method"`
			Params  json.RawMessage `json:"params"`
		}
		fail := func(status, code int, msg string) error {
			id := req.ID
			if len(id) == 0 {
				id = json.RawMessage("null")
			}
			return c.Status(status).JSON(fiber.Map{"jsonrpc": "2.0", "id": id, "error": fiber.Map{"code": code, "message": msg}})
		}
		reply := func(result any) error {
			return c.JSON(fiber.Map{"jsonrpc": "2.0", "id": req.ID, "result": result})
		}
		if !json.Valid(c.Body()) {
			return fail(fiber.StatusBadRequest, rpcParseError, "invalid JSON")
		}
		if err := json.Unmarshal(c.Body(), &req); err != nil || req.JSONRPC != "2.0" || req.Method == "" {
			return fail(fiber.StatusBadRequest, rpcInvalidRequest, "expected one JSON-RPC 2.0 request")
		}
		if len(req.ID) == 0 { // a notification
			return c.SendStatus(fiber.StatusAccepted)
		}
		switch req.Method {
		case "initialize":
			var p struct {
				ProtocolVersion string `json:"protocolVersion"`
			}
			_ = json.Unmarshal(req.Params, &p)
			if !slices.Contains(mcpProtocolVersions, p.ProtocolVersion) {
				p.ProtocolVersion = mcpProtocolVersions[0]
			}
			return reply(fiber.Map{
				"protocolVersion": p.ProtocolVersion,
				"capabilities":    fiber.Map{"tools": fiber.Map{}},
				"serverInfo":      fiber.Map{"name": "aegis", "version": "1"},
			})
		case "ping":
			return reply(fiber.Map{})
		case "tools/list":
			who, _ := auth.PrincipalFrom(c)
			return reply(fiber.Map{"tools": serviceAccountToolsOf(who, mcpRPCTools(reg, gate))})
		case "tools/call":
			var p struct {
				Name      string         `json:"name"`
				Arguments map[string]any `json:"arguments"`
			}
			if err := json.Unmarshal(req.Params, &p); err != nil || p.Name == "" {
				return fail(fiber.StatusOK, rpcInvalidParams, "expected name and arguments")
			}
			text, isError := mcpRPCCall(c, reg, gate, p.Name, p.Arguments)
			return reply(fiber.Map{"content": []fiber.Map{{"type": "text", "text": text}}, "isError": isError})
		}
		return fail(fiber.StatusOK, rpcNoMethod, "unknown method "+req.Method)
	}
}

func mcpRPCCall(c fiber.Ctx, reg *MCPRegistry, gate *PolicyGate, name string, args map[string]any) (text string, isError bool) {
	if args == nil {
		args = map[string]any{}
	}
	// A model cannot set ApprovalIDHeader. The ID is taken out because the
	// approval covers the arguments without it.
	approvalID, _ := args["approval_id"].(string)
	delete(args, "approval_id")
	if name == "aegis_await" {
		limit := float64(mcpRPCAwaitMax.Milliseconds())
		if ms, ok := args["timeout_ms"].(float64); args["timeout_ms"] == nil || ok && ms > limit {
			args["timeout_ms"] = mcpRPCAwaitMax.Milliseconds()
		}
	}
	raw, err := json.Marshal(args)
	if err != nil {
		return err.Error(), true
	}
	p, _ := auth.PrincipalFrom(c)
	status, body := callMCPTool(c, p, reg, gate, name, raw, approvalID)
	text, ok := body.(string)
	if !ok {
		b, _ := json.Marshal(body)
		text = string(b)
	}
	if status == fiber.StatusAccepted {
		var pending struct {
			ApprovalID string `json:"approval_id"`
		}
		_ = json.Unmarshal([]byte(text), &pending)
		return fmt.Sprintf("Not run yet: a human must approve this call. Once %s is approved, repeat the call with the same arguments and approval_id=%q.",
			pending.ApprovalID, pending.ApprovalID), true
	}
	return text, status >= 300
}

// mcpRPCTools adds the approval_id argument to the tools that may need it.
func mcpRPCTools(reg *MCPRegistry, gate *PolicyGate) []MCPTool {
	tools := reg.ToolsList()
	if gate == nil {
		return tools
	}
	for i, t := range tools {
		if gate.cfg.Evaluate(t.Name, "{}") != approval.DecisionAsk {
			continue
		}
		var schema map[string]any
		if json.Unmarshal(t.InputSchema, &schema) != nil {
			continue
		}
		props, _ := schema["properties"].(map[string]any)
		if props == nil {
			props = map[string]any{}
		}
		props["approval_id"] = map[string]any{"type": "string",
			"description": "Leave out on the first call. If the answer names an approval, repeat the call with it once a human has approved"}
		schema["properties"] = props
		if b, err := json.Marshal(schema); err == nil {
			tools[i].InputSchema = b
		}
	}
	return tools
}
