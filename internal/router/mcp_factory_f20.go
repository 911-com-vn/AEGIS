// Package router - F20 read-only MCP tools (§7, R13).
//
// Exactly two tools, both read-only, both workspace-scoped through the verified
// bearer principal (finding F3). There is deliberately NO MCP tool to write
// artifacts, run improvements or approve proposals.
package router

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/factory/definition"
	"github.com/aegis/aegis/internal/factory/metrics"
)

var errF20InvalidParams = errors.New("-32602: invalid params")

// RegisterF20MCPTools adds aegis_factory_metrics and aegis_improvement_list to
// an MCPRegistry. Mount the registry with RegisterMCPToolRoutesWithPolicy so
// PolicyGate R13 applies to both tools.
func RegisterF20MCPTools(reg *MCPRegistry, deps F20Deps) {
	if reg == nil {
		return
	}
	reg.Register(MCPTool{
		Name:        "aegis_factory_metrics",
		Description: "Read F20 factory metrics (spend, efficiency, DORA productivity, scorers, autonomy, adoption, self-improvement)",
		InputSchema: rawSchema(`{"type":"object","properties":{"factory_id":{"type":"string"},"from":{"type":"string"},"to":{"type":"string"},"granularity":{"type":"string","enum":["day","week","month"]},"refresh":{"type":"boolean"}},"required":["factory_id"]}`),
	}, func(ctx context.Context, args json.RawMessage) (any, error) {
		p, ok := auth.PrincipalFromContext(ctx)
		if !ok || p.ID == "" {
			return nil, errMCPNotFound
		}
		var req struct {
			FactoryID   string `json:"factory_id"`
			From        string `json:"from"`
			To          string `json:"to"`
			Granularity string `json:"granularity"`
			Refresh     bool   `json:"refresh"`
		}
		if err := json.Unmarshal(args, &req); err != nil || req.FactoryID == "" {
			return nil, errF20InvalidParams
		}
		f, err := deps.f20MCPFactory(ctx, req.FactoryID, p)
		if err != nil {
			return nil, err
		}
		if deps.Metrics == nil {
			return nil, errors.New("metrics.unavailable")
		}
		to := time.Now().UTC()
		if req.To != "" {
			to, err = parseF20Time(req.To)
			if err != nil {
				return nil, errF20InvalidParams
			}
		}
		from := to.Add(-30 * 24 * time.Hour)
		if req.From != "" {
			from, err = parseF20Time(req.From)
			if err != nil {
				return nil, errF20InvalidParams
			}
		}
		granularity := req.Granularity
		if granularity == "" {
			granularity = "day"
		}
		env, err := deps.Metrics.Get(ctx, f.ID, from, to, granularity, req.Refresh)
		switch {
		case errors.Is(err, metrics.ErrBadRange), errors.Is(err, metrics.ErrRangeTooLarge), errors.Is(err, metrics.ErrBadGranularity):
			return nil, errF20InvalidParams
		case errors.Is(err, metrics.ErrRefreshThrottled):
			return nil, errors.New("metrics.refresh_throttled")
		case err != nil:
			return nil, err
		}
		return env, nil
	}, false)

	reg.Register(MCPTool{
		Name:        "aegis_improvement_list",
		Description: "Read F20 self-improvement proposals for a factory",
		InputSchema: rawSchema(`{"type":"object","properties":{"factory_id":{"type":"string"},"status":{"type":"string"},"limit":{"type":"integer"}},"required":["factory_id"]}`),
	}, func(ctx context.Context, args json.RawMessage) (any, error) {
		p, ok := auth.PrincipalFromContext(ctx)
		if !ok || p.ID == "" {
			return nil, errMCPNotFound
		}
		var req struct {
			FactoryID string `json:"factory_id"`
			Status    string `json:"status"`
			Limit     int    `json:"limit"`
		}
		if err := json.Unmarshal(args, &req); err != nil || req.FactoryID == "" {
			return nil, errF20InvalidParams
		}
		f, err := deps.f20MCPFactory(ctx, req.FactoryID, p)
		if err != nil {
			return nil, err
		}
		if deps.SelfImproveStore == nil {
			return nil, errors.New("self_improvement.unavailable")
		}
		items, next, err := deps.SelfImproveStore.ListProposals(ctx, f.ID, req.Status, "", "", f20MCPLimit(req.Limit))
		if err != nil {
			return nil, err
		}
		resp := map[string]any{"items": items}
		if next != "" {
			resp["next_cursor"] = next
		}
		return resp, nil
	}, false)
}

func f20MCPLimit(n int) int {
	if n <= 0 {
		return 20
	}
	if n > 200 {
		return 200
	}
	return n
}

func (d F20Deps) f20MCPFactory(ctx context.Context, factoryID string, p auth.Principal) (definition.Factory, error) {
	if d.Factories == nil || !definition.IsValidFactoryID(factoryID) {
		return definition.Factory{}, errMCPNotFound
	}
	f, err := d.Factories.GetFactory(ctx, factoryID)
	if err != nil || !p.HasWorkspaceAccess(f.WorkspaceID) {
		return definition.Factory{}, errMCPNotFound
	}
	return f, nil
}
