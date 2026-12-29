// Package router - F16 work item MCP tools (design §8).
// All 4 handlers receive the verified principal through context (F15 fix F3)
// and go through PolicyGate R13. There is no gate-decision tool by design.
package router

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/factory/workitem"
)

func RegisterWorkItemMCPTools(reg *MCPRegistry, svc *workitem.Service) {
	if reg == nil || svc == nil {
		return
	}
	reg.Register(MCPTool{
		Name:        "aegis_work_item_create",
		Description: "Create a work item pinned to a factory definition snapshot",
		InputSchema: rawSchema(`{"type":"object","properties":{"factory_id":{"type":"string"},"title":{"type":"string"},"body":{"type":"string"},"definition_snapshot_id":{"type":"string"},"budget_usd":{"type":"number"},"start_stage":{"type":"string"},"idempotency_key":{"type":"string"}},"required":["factory_id","title","body"]}`),
	}, func(ctx context.Context, args json.RawMessage) (any, error) {
		p, ok := auth.PrincipalFromContext(ctx)
		if !ok {
			return nil, errMCPNotFound
		}
		var in workitem.CreateInput
		if err := json.Unmarshal(args, &in); err != nil {
			return nil, errors.New("invalid_request")
		}
		fac, err := svc.GetFactory(ctx, in.FactoryID)
		if err != nil || !p.HasWorkspaceAccess(fac.WorkspaceID) {
			return nil, errMCPNotFound
		}
		in.WorkspaceID = fac.WorkspaceID
		in.CreatedBy = p.ID
		in.ActorType = "agent"
		// F19-F1: MCP callers always create source="mcp" with no caller-supplied
		// external source_ref targets.
		in.Source = "mcp"
		in.SourceRef = nil
		in.VerifiedDelivery = false
		wi, replay, err := svc.Create(ctx, in)
		if err != nil {
			return nil, err
		}
		resp := map[string]any{"id": wi.ID, "factory_id": wi.FactoryID, "state": wi.State,
			"definition_snapshot_id": wi.DefinitionSnapshotID, "budget_task_id": wi.BudgetTaskID}
		if replay {
			resp["idempotent_replay"] = true
		}
		return resp, nil
	}, false)

	reg.Register(MCPTool{
		Name:        "aegis_work_item_get",
		Description: "Read work item state, events and open gates",
		InputSchema: rawSchema(`{"type":"object","properties":{"work_item_id":{"type":"string"},"after_seq":{"type":"integer"}},"required":["work_item_id"]}`),
	}, func(ctx context.Context, args json.RawMessage) (any, error) {
		p, ok := auth.PrincipalFromContext(ctx)
		if !ok {
			return nil, errMCPNotFound
		}
		var req struct {
			WorkItemID string `json:"work_item_id"`
			AfterSeq   int64  `json:"after_seq"`
		}
		if err := json.Unmarshal(args, &req); err != nil {
			return nil, errors.New("invalid_request")
		}
		wi, err := svc.Get(ctx, req.WorkItemID)
		if err != nil || !p.HasWorkspaceAccess(wi.WorkspaceID) {
			return nil, errMCPNotFound
		}
		events, lastSeq, err := svc.Events(ctx, wi.ID, req.AfterSeq, 200, "")
		if err != nil {
			return nil, err
		}
		gates, _ := svc.Store().OpenGates(ctx, wi.ID)
		return map[string]any{"work_item": wi, "events": events, "open_gates": gates, "last_seq": lastSeq}, nil
	}, false)

	reg.Register(MCPTool{
		Name:        "aegis_work_item_followup",
		Description: "Reply to a work item foreman or unblock a paused item",
		InputSchema: rawSchema(`{"type":"object","properties":{"work_item_id":{"type":"string"},"body":{"type":"string"},"budget_usd":{"type":"number"}},"required":["work_item_id","body"]}`),
	}, func(ctx context.Context, args json.RawMessage) (any, error) {
		p, ok := auth.PrincipalFromContext(ctx)
		if !ok {
			return nil, errMCPNotFound
		}
		var req struct {
			WorkItemID string  `json:"work_item_id"`
			Body       string  `json:"body"`
			BudgetUSD  float64 `json:"budget_usd"`
		}
		if err := json.Unmarshal(args, &req); err != nil {
			return nil, errors.New("invalid_request")
		}
		wi, err := svc.Get(ctx, req.WorkItemID)
		if err != nil || !p.HasWorkspaceAccess(wi.WorkspaceID) {
			return nil, errMCPNotFound
		}
		if p.ServiceAccountID != "" && req.BudgetUSD != 0 {
			return nil, mcpFail(403, "service_account_cannot_raise_budget")
		}
		msg, wi, err := svc.Followup(ctx, req.WorkItemID, req.Body, "", req.BudgetUSD, "agent", p.ID)
		if err != nil {
			return nil, err
		}
		return map[string]any{"accepted": true, "work_item_id": wi.ID, "state": wi.State, "message_id": msg.ID}, nil
	}, false)

	reg.Register(MCPTool{
		Name:        "aegis_work_item_hand_back",
		Description: "Hand a work item back to the factory foreman with a note",
		InputSchema: rawSchema(`{"type":"object","properties":{"work_item_id":{"type":"string"},"note":{"type":"string"},"branch":{"type":"string"},"pr_url":{"type":"string"},"head_sha":{"type":"string"}},"required":["work_item_id","note"]}`),
	}, func(ctx context.Context, args json.RawMessage) (any, error) {
		p, ok := auth.PrincipalFromContext(ctx)
		if !ok {
			return nil, errMCPNotFound
		}
		var req struct {
			WorkItemID string `json:"work_item_id"`
			Note       string `json:"note"`
			Branch     string `json:"branch"`
			PRURL      string `json:"pr_url"`
			HeadSHA    string `json:"head_sha"`
		}
		if err := json.Unmarshal(args, &req); err != nil {
			return nil, errors.New("invalid_request")
		}
		wi, err := svc.Get(ctx, req.WorkItemID)
		if err != nil || !p.HasWorkspaceAccess(wi.WorkspaceID) {
			return nil, errMCPNotFound
		}
		wi, seq, msgID, err := svc.HandBack(ctx, req.WorkItemID, req.Note, req.Branch, req.PRURL, req.HeadSHA, p.ID)
		if err != nil {
			return nil, err
		}
		return map[string]any{"work_item_id": wi.ID, "state": wi.State, "event_seq": seq, "message_id": msgID}, nil
	}, false)
}
