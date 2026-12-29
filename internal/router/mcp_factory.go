// Package router - F15 Factory Definition MCP tools (design §9).
//
// Two read-only tools via the shared MCPRegistry (PolicyGate R13):
//   - aegis_factory_list
//   - aegis_factory_validate
//
// There is deliberately NO apply/rollback/sync tool: mutations require a human
// principal on REST (D5, R17). Principal and workspace scope come from the
// verified bearer context, never from tool arguments (finding F3).
package router

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/factory/definition"
)

// errMCPNotFound maps to HTTP 404 on /mcp/tools/:name so cross-workspace
// factories are indistinguishable from missing ones (design §9, §11).
var errMCPNotFound = errors.New("not_found")

// sanitizeMCPArgs binds principal_id to the verified bearer principal and
// rejects workspace_id values outside the principal's workspaces.
func sanitizeMCPArgs(body []byte, p auth.Principal) (json.RawMessage, bool) {
	args := map[string]any{}
	if len(body) > 0 {
		if err := json.Unmarshal(body, &args); err != nil {
			return json.RawMessage(`{}`), true // let the tool respond to malformed args
		}
	}
	if args == nil { // the body was null
		args = map[string]any{}
	}
	delete(args, "principal_id")
	if p.ID != "" {
		args["principal_id"] = p.ID
	}
	if ws, ok := args["workspace_id"].(string); ok && ws != "" {
		allowed := false
		for _, w := range p.Workspaces {
			if w == ws {
				allowed = true
				break
			}
		}
		if !allowed {
			return nil, false
		}
	}
	b, err := json.Marshal(args)
	if err != nil {
		return json.RawMessage(`{}`), true
	}
	return json.RawMessage(b), true
}

// RegisterFactoryMCPTools adds the 2 read-only F15 tools to an MCPRegistry.
func RegisterFactoryMCPTools(reg *MCPRegistry, store FactoryStore, git FactoryGitFetcher) {
	if reg == nil || store == nil {
		return
	}
	reg.Register(MCPTool{
		Name:        "aegis_factory_list",
		Description: "List factories visible to the caller's workspace",
		InputSchema: rawSchema(`{"type":"object","properties":{"workspace_id":{"type":"string"},"limit":{"type":"integer"},"cursor":{"type":"string"}}}`),
	}, func(ctx context.Context, args json.RawMessage) (any, error) {
		p, ok := auth.PrincipalFromContext(ctx)
		if !ok {
			return nil, errMCPNotFound
		}
		var req struct {
			WorkspaceID string `json:"workspace_id"`
			Limit       int    `json:"limit"`
			Cursor      string `json:"cursor"`
		}
		if err := json.Unmarshal(args, &req); err != nil {
			return nil, errors.New("bad_request")
		}
		workspaces := append([]string{}, p.Workspaces...)
		if req.WorkspaceID != "" {
			allowed := false
			for _, w := range workspaces {
				if w == req.WorkspaceID {
					allowed = true
					break
				}
			}
			if !allowed {
				return nil, errMCPNotFound
			}
			workspaces = []string{req.WorkspaceID}
		}
		if len(workspaces) == 0 {
			return map[string]any{"items": []any{}}, nil
		}
		items, next, err := store.ListFactories(ctx, workspaces, req.Cursor, clampFactoryLimitInt(req.Limit))
		if err != nil {
			return nil, err
		}
		out := make([]map[string]any, 0, len(items))
		for _, f := range items {
			if factoryReadable(p, f.WorkspaceID, f.ID) {
				out = append(out, factoryDTO(f))
			}
		}
		resp := map[string]any{"items": out}
		if next != "" {
			resp["next_cursor"] = next
		}
		return resp, nil
	}, false)

	reg.Register(MCPTool{
		Name:        "aegis_factory_validate",
		Description: "Read-only validation of a factory definition (files or git commit)",
		InputSchema: rawSchema(`{"type":"object","properties":{"workspace_id":{"type":"string"},"factory_id":{"type":"string"},"files":{"type":"array","items":{"type":"object","properties":{"path":{"type":"string"},"content":{"type":"string"}},"required":["path","content"]}},"source":{"type":"string","enum":["git"]},"commit":{"type":"string"},"ref":{"type":"string"}},"required":["workspace_id"]}`),
	}, func(ctx context.Context, args json.RawMessage) (any, error) {
		p, ok := auth.PrincipalFromContext(ctx)
		if !ok {
			return nil, errMCPNotFound
		}
		var req struct {
			WorkspaceID string             `json:"workspace_id"`
			FactoryID   string             `json:"factory_id"`
			Files       []factoryFileInput `json:"files"`
			Source      string             `json:"source"`
			Commit      string             `json:"commit"`
			Ref         string             `json:"ref"`
		}
		if err := json.Unmarshal(args, &req); err != nil {
			return nil, errors.New("bad_request")
		}
		if req.WorkspaceID == "" || !p.HasWorkspaceAccess(req.WorkspaceID) {
			return nil, errMCPNotFound
		}
		hasFiles := len(req.Files) > 0
		hasGit := req.Source == "git" && req.FactoryID != ""
		if hasFiles == hasGit {
			return nil, errors.New("bad_request")
		}
		opts := factoryOptions()
		opts.WorkspaceID = req.WorkspaceID

		if hasFiles {
			files, status := factoryValidateFiles(req.Files)
			if status != 0 {
				return nil, errors.New("definition_too_large")
			}
			res, _, _ := factoryValidateDefinition(files, opts)
			return validationResponse(res, nil), nil
		}

		f, err := store.GetFactory(ctx, req.FactoryID)
		if err != nil || f.WorkspaceID != req.WorkspaceID || f.Source != "git" || git == nil {
			return nil, errMCPNotFound
		}
		ref := orDefaultString(req.Ref, f.GitRef)
		g, gerr := git.ValidateGit(ctx, definition.GitDefinitionRequest{
			ExpectedRepo: f.GitRepo, Repo: f.GitRepo, GitRef: f.GitRef,
			GitPath: f.GitPath, Ref: ref, Commit: req.Commit, Options: opts,
		})
		if gerr != nil {
			return nil, gerr
		}
		resp := validationResponse(g.Result, g.Diagnostics)
		if g.Result != nil {
			resp.OK = g.Result.OK
		} else {
			resp.OK = !hasErrorDiagnostics(g.Diagnostics)
		}
		return resp, nil
	}, false)
}

func clampFactoryLimitInt(n int) int {
	if n <= 0 {
		return 20
	}
	if n > 100 {
		return 100
	}
	return n
}
