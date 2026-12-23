// Package router - F21 Workspace Dynamic DB MCP tools (spec §6, R13).
//
// Exactly three tools registered on the shared MCPRegistry:
//   - aegis_ws_table_list
//   - aegis_ws_record_query
//   - aegis_ws_record_upsert
//
// Workspace scope is derived from the verified bearer principal, NEVER from
// tool arguments (finding F3, F21 §6). Mount the registry with
// RegisterMCPToolRoutesWithPolicy so PolicyGate R13 applies to all three.
//
// Error map through RegisterMCPToolRoutesWithPolicy:
//   - invalid args              -> "-32602: invalid params" (HTTP 400)
//   - unknown/cross-workspace   -> errMCPNotFound (HTTP 404)
//   - access_policy denied      -> errF21MCPForbidden (HTTP 403)
package router

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/factory/definition"
)

var errF21InvalidParams = errors.New("-32602: invalid params")

// errF21MCPForbidden maps to HTTP 403 through RegisterMCPToolRoutesWithPolicy
// (which already unwraps *definition.GitError.HTTPStatus).
func errF21MCPForbidden(msg string) error {
	return &definition.GitError{
		Code: "forbidden", Message: msg, HTTPStatus: http.StatusForbidden,
	}
}

// f21MCPWorkspace resolves the caller's workspace strictly from the principal.
func f21MCPWorkspace(p auth.Principal) (string, error) {
	if p.ID == "" || len(p.Workspaces) == 0 || p.Workspaces[0] == "" {
		return "", errMCPNotFound
	}
	return p.Workspaces[0], nil
}

// f21MCPTable returns the table only if it belongs to the principal's workspace.
func f21MCPTable(ctx context.Context, deps F21Deps, wsID, slug string) (F21Table, error) {
	if deps.Data == nil || slug == "" || !f21SlugRe.MatchString(slug) {
		return F21Table{}, errMCPNotFound
	}
	t, err := deps.Data.GetTable(ctx, wsID, slug)
	if err != nil || t.WorkspaceID != wsID || t.Slug != slug {
		return F21Table{}, errMCPNotFound
	}
	return t, nil
}

func f21MCPTableFor(ctx context.Context, deps F21Deps, wsID, slug string, p *auth.Principal) (F21Table, error) {
	t, err := f21MCPTable(ctx, deps, wsID, slug)
	if err != nil {
		return F21Table{}, err
	}
	if f21TableAccessDecision(t.AccessPolicy, p) == "deny" {
		return F21Table{}, errF21MCPForbidden("table access denied")
	}
	return t, nil
}

// f21TableAccessDecision is a conservative allowlist check over access_policy.
// Unknown/empty policies default to allow for workspace members; explicit
// "deny" or {"mcp": false} refuses MCP access with 403.
func f21TableAccessDecision(policy map[string]any, p *auth.Principal) string {
	if len(policy) == 0 {
		return "allow"
	}
	if v, ok := policy["mcp"]; ok {
		if b, ok := v.(bool); ok && !b {
			return "deny"
		}
		if s, ok := v.(string); ok && s == "deny" {
			return "deny"
		}
	}
	if v, ok := policy["access"]; ok {
		if s, ok := v.(string); ok && s == "deny" {
			return "deny"
		}
	}
	if p != nil && p.Kind == auth.KindAgent {
		if v, ok := policy["agents"]; ok {
			if b, ok := v.(bool); ok && !b {
				return "deny"
			}
		}
	}
	return "allow"
}

// RegisterF21MCPTools registers the three F21 dynamic-DB tools on reg.
func RegisterF21MCPTools(reg *MCPRegistry, deps F21Deps) {
	if reg == nil {
		return
	}

	reg.Register(MCPTool{
		Name:        "aegis_ws_table_list",
		Description: "List dynamic tables in the caller's workspace",
		InputSchema: rawSchema(`{"type":"object","properties":{"limit":{"type":"integer"}}}`),
	}, func(ctx context.Context, args json.RawMessage) (any, error) {
		p, ok := auth.PrincipalFromContext(ctx)
		if !ok {
			return nil, errMCPNotFound
		}
		wsID, err := f21MCPWorkspace(p)
		if err != nil {
			return nil, err
		}
		var req struct {
			Limit int `json:"limit"`
		}
		if len(args) > 0 && json.Unmarshal(args, &req) != nil {
			return nil, errF21InvalidParams
		}
		if deps.Data == nil {
			return nil, errors.New("data.unavailable")
		}
		rows, err := deps.Data.ListTables(ctx, wsID)
		if err != nil {
			return nil, errMCPNotFound
		}
		limit := f20MCPLimit(req.Limit)
		items := make([]fiberMap, 0, limit)
		for _, r := range rows {
			if r.WorkspaceID != wsID {
				continue
			}
			if f21TableAccessDecision(r.AccessPolicy, &p) == "deny" {
				continue
			}
			items = append(items, fiberMap{
				"id": r.ID, "workspace_id": r.WorkspaceID, "slug": r.Slug,
				"display_name": r.DisplayName, "schema_version": r.SchemaVersion,
				"fields": f21MCPFields(r.Fields),
			})
			if len(items) >= limit {
				break
			}
		}
		return fiberMap{"workspace_id": wsID, "items": items}, nil
	}, false)

	reg.Register(MCPTool{
		Name:        "aegis_ws_record_query",
		Description: "Query records from a dynamic table in the caller's workspace",
		InputSchema: rawSchema(`{"type":"object","properties":{"table_slug":{"type":"string"},"filter":{"type":"object"},"limit":{"type":"integer"},"offset":{"type":"integer"}},"required":["table_slug"]}`),
	}, func(ctx context.Context, args json.RawMessage) (any, error) {
		p, ok := auth.PrincipalFromContext(ctx)
		if !ok {
			return nil, errMCPNotFound
		}
		wsID, err := f21MCPWorkspace(p)
		if err != nil {
			return nil, err
		}
		var req struct {
			TableSlug string         `json:"table_slug"`
			Filter    map[string]any `json:"filter"`
			Limit     int            `json:"limit"`
			Offset    int            `json:"offset"`
		}
		if json.Unmarshal(args, &req) != nil || req.TableSlug == "" || req.Offset < 0 {
			return nil, errF21InvalidParams
		}
		if _, err := f21MCPTableFor(ctx, deps, wsID, req.TableSlug, &p); err != nil {
			return nil, err
		}
		rows, err := deps.Data.ListRecords(ctx, wsID, req.TableSlug, req.Filter, f20MCPLimit(req.Limit), req.Offset)
		if err != nil {
			return nil, errMCPNotFound
		}
		items := make([]fiberMap, 0, len(rows))
		for _, r := range rows {
			if r.WorkspaceID != wsID {
				continue
			}
			items = append(items, f21MCPRecordDTO(r))
		}
		return fiberMap{"workspace_id": wsID, "items": items}, nil
	}, false)

	reg.Register(MCPTool{
		Name:        "aegis_ws_record_upsert",
		Description: "Create or update a record in a dynamic table in the caller's workspace",
		InputSchema: rawSchema(`{"type":"object","properties":{"table_slug":{"type":"string"},"record_id":{"type":"string"},"data":{"type":"object"}},"required":["table_slug","data"]}`),
	}, func(ctx context.Context, args json.RawMessage) (any, error) {
		p, ok := auth.PrincipalFromContext(ctx)
		if !ok {
			return nil, errMCPNotFound
		}
		wsID, err := f21MCPWorkspace(p)
		if err != nil {
			return nil, err
		}
		var req struct {
			TableSlug string         `json:"table_slug"`
			RecordID  string         `json:"record_id"`
			Data      map[string]any `json:"data"`
		}
		if json.Unmarshal(args, &req) != nil || req.TableSlug == "" || len(req.Data) == 0 {
			return nil, errF21InvalidParams
		}
		table, err := f21MCPTableFor(ctx, deps, wsID, req.TableSlug, &p)
		if err != nil {
			return nil, err
		}
		if table.AccessPolicy["read_only"] == true {
			return nil, errF21MCPForbidden("table is read-only")
		}
		var row F21Record
		if req.RecordID == "" {
			row, err = deps.Data.CreateRecord(ctx, wsID, req.TableSlug, req.Data, p.ID)
		} else {
			row, err = deps.Data.UpdateRecord(ctx, wsID, req.TableSlug, req.RecordID, req.Data, p.ID)
		}
		if err != nil || row.WorkspaceID != wsID {
			return nil, errMCPNotFound
		}
		return fiberMap{"workspace_id": wsID, "record": f21MCPRecordDTO(row)}, nil
	}, false)
}

type fiberMap = map[string]any

func f21MCPFields(fields []F21Field) []fiberMap {
	out := make([]fiberMap, 0, len(fields))
	for _, f := range fields {
		cfg := f.Config
		if cfg == nil {
			cfg = map[string]any{}
		}
		out = append(out, fiberMap{
			"id": f.ID, "name": f.Name, "field_type": f.FieldType,
			"config": cfg, "required": f.Required,
		})
	}
	return out
}

func f21MCPRecordDTO(r F21Record) fiberMap {
	return fiberMap{
		"id": r.ID, "workspace_id": r.WorkspaceID, "table_id": r.TableID,
		"data": r.Data, "version": r.Version,
		"created_by": r.CreatedBy, "updated_by": r.UpdatedBy,
		"created_at": r.CreatedAt, "updated_at": r.UpdatedAt,
	}
}
