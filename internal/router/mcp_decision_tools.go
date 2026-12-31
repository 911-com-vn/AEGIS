package router

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/cluster"
	"github.com/gofiber/fiber/v3"
)

// RegisterNodeDecisionMCPTools registers three S11-safe, bounded Gateway MCP
// tools backed by DecisionProxy so ANY MCP-capable agent (Claude, Codex,
// OpenCode, Antigravity/AGY, or future ACP v1 agents) can invoke calibrated
// Gemini Decision 2 evaluators without holding any external API key.
func RegisterNodeDecisionMCPTools(reg *MCPRegistry, proxy *DecisionProxy, runs cluster.RunStore) {
	if reg == nil || proxy == nil {
		return
	}

	resolveCtx := func(ctx context.Context, explicitWS string) (wsID, runID string, err error) {
		p, ok := auth.PrincipalFromContext(ctx)
		if !ok || p.ID == "" {
			return "", "", errMCPNotFound
		}
		wsID = explicitWS
		if wsID == "" && len(p.Workspaces) > 0 {
			wsID = p.Workspaces[0]
		}
		if wsID == "" || !p.HasWorkspaceAccess(wsID) {
			return "", "", errMCPNotFound
		}
		if p.RunID != "" {
			if runs == nil {
				return "", "", errMCPNotFound
			}
			rec, ok := runs.Record(p.RunID)
			if !ok || (rec.WorkspaceID != "" && rec.WorkspaceID != wsID) {
				return "", "", errMCPNotFound
			}
			runID = p.RunID
		}
		return wsID, runID, nil
	}

	reg.Register(MCPTool{
		Name:        "aegis_rank_candidates",
		Description: "Rank up to 25 candidate file paths/snippets by relevance to a query in ~180ms using calibrated Decision 2 scoring so you only open the most relevant files.",
		InputSchema: rawSchema(`{"type":"object","required":["query","candidates"],"properties":{` +
			`"query":{"type":"string","description":"Task or bug description to match against"},` +
			`"top_k":{"type":"integer","minimum":1,"maximum":10,"default":5},` +
			`"workspace_id":{"type":"string"},` +
			`"candidates":{"type":"array","maxItems":25,"items":{"type":"object","required":["id","text"],"properties":{` +
			`"id":{"type":"string"},"source":{"type":"string"},"text":{"type":"string"}}}}}}`),
	}, func(ctx context.Context, raw json.RawMessage) (any, error) {
		var meta struct {
			WorkspaceID string `json:"workspace_id"`
			Query       string `json:"query"`
		}
		if err := mcpArgs(raw, &meta); err != nil {
			return nil, err
		}
		if len(meta.Query) == 0 || len(meta.Query) > 2000 {
			return nil, mcpFail(fiber.StatusBadRequest, "query must be 1..2000 chars")
		}
		wsID, runID, err := resolveCtx(ctx, meta.WorkspaceID)
		if err != nil {
			return nil, err
		}
		resp, err := proxy.HandleOp(ctx, wsID, runID, "rank_candidates", raw)
		if err != nil && errors.Is(err, ErrDecisionQuotaExceeded) {
			return resp, nil
		}
		if err != nil {
			return nil, mcpFail(fiber.StatusBadRequest, err.Error())
		}
		return resp, nil
	}, false)

	reg.Register(MCPTool{
		Name:        "aegis_triage_failure",
		Description: "Classify a failing build/test/verify command (~170ms) into code_bug, flaky_unrelated, infra_env_error, or spec_ambiguous with an actionable hint.",
		InputSchema: rawSchema(`{"type":"object","required":["error_tail"],"properties":{` +
			`"command":{"type":"string"},` +
			`"exit_code":{"type":"integer"},` +
			`"error_tail":{"type":"string","description":"Last ~100 lines of error output"},` +
			`"workspace_id":{"type":"string"}}}`),
	}, func(ctx context.Context, raw json.RawMessage) (any, error) {
		var meta struct {
			WorkspaceID string `json:"workspace_id"`
			ErrorTail   string `json:"error_tail"`
		}
		if err := mcpArgs(raw, &meta); err != nil {
			return nil, err
		}
		if len(meta.ErrorTail) == 0 {
			return nil, mcpFail(fiber.StatusBadRequest, "error_tail is required")
		}
		wsID, runID, err := resolveCtx(ctx, meta.WorkspaceID)
		if err != nil {
			return nil, err
		}
		resp, err := proxy.HandleOp(ctx, wsID, runID, "triage_failure", raw)
		if err != nil && errors.Is(err, ErrDecisionQuotaExceeded) {
			return resp, nil
		}
		if err != nil {
			return nil, mcpFail(fiber.StatusBadRequest, err.Error())
		}
		return resp, nil
	}, false)

	reg.Register(MCPTool{
		Name:        "aegis_check_proof",
		Description: "Fast (~200ms) pre-finish check verifying whether your diff and test evidence prove the task order without weakening tests or touching forbidden scope.",
		InputSchema: rawSchema(`{"type":"object","required":["task_summary"],"properties":{` +
			`"task_summary":{"type":"string"},` +
			`"diff_stat":{"type":"string"},` +
			`"test_summary":{"type":"string"},` +
			`"answer_tail":{"type":"string"},` +
			`"workspace_id":{"type":"string"}}}`),
	}, func(ctx context.Context, raw json.RawMessage) (any, error) {
		var meta struct {
			WorkspaceID string `json:"workspace_id"`
			TaskSummary string `json:"task_summary"`
		}
		if err := mcpArgs(raw, &meta); err != nil {
			return nil, err
		}
		if len(meta.TaskSummary) == 0 {
			return nil, mcpFail(fiber.StatusBadRequest, "task_summary is required")
		}
		wsID, runID, err := resolveCtx(ctx, meta.WorkspaceID)
		if err != nil {
			return nil, err
		}
		resp, err := proxy.HandleOp(ctx, wsID, runID, "verify_proof", raw)
		if err != nil && errors.Is(err, ErrDecisionQuotaExceeded) {
			return resp, nil
		}
		if err != nil {
			return nil, mcpFail(fiber.StatusBadRequest, err.Error())
		}
		return resp, nil
	}, false)
}
