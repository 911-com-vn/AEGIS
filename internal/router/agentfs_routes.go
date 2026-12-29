package router

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"

	"github.com/aegis/aegis/internal/agentfs"
	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/pages"
)

// AgentFSDeps backs AG-09 shared Postgres file store routes and MCP tools.
type AgentFSDeps struct {
	Store          agentfs.Store
	Ledger         audit.Ledger
	WorkItemLookup func(ctx context.Context, workspaceID, workItemID string) (factoryID string, found bool, err error)
}

func agentFSError(err error) (int, fiber.Map) {
	var conflict *pages.ConflictError
	switch {
	case errors.As(err, &conflict):
		return http.StatusConflict, fiber.Map{"error": "revision_conflict", "current_revision": conflict.Current}
	case errors.Is(err, agentfs.ErrNamespaceForbidden):
		return http.StatusForbidden, fiber.Map{"error": err.Error()}
	case errors.Is(err, agentfs.ErrIdentityRequired), errors.Is(err, pages.ErrPath),
		errors.Is(err, pages.ErrContent), errors.Is(err, agentfs.ErrSecretContent),
		errors.Is(err, agentfs.ErrInvalidLineRange):
		return http.StatusBadRequest, fiber.Map{"error": err.Error()}
	case errors.Is(err, agentfs.ErrQuotaExceeded), errors.Is(err, pages.ErrTooLarge):
		return http.StatusRequestEntityTooLarge, fiber.Map{"error": err.Error()}
	case errors.Is(err, agentfs.ErrReadOnly):
		return http.StatusForbidden, fiber.Map{"error": err.Error()}
	case errors.Is(err, pages.ErrNotFound):
		return http.StatusNotFound, fiber.Map{"error": err.Error()}
	default:
		return http.StatusInternalServerError, fiber.Map{"error": "internal_error"}
	}
}

// RegisterAgentFSRoutes mounts /api/v1/workspaces/:ws/agent-files/* (AG-09).
// Namespace is ALWAYS resolved from the verified principal and path workspace.
func RegisterAgentFSRoutes(api fiber.Router, d AgentFSDeps) {
	if api == nil || d.Store.Pages.DB == nil {
		return
	}
	resolve := func(c fiber.Ctx) (auth.Principal, agentfs.ResolvedSpace, bool) {
		p, ok := auth.PrincipalFrom(c)
		if !ok {
			_ = c.Status(http.StatusUnauthorized).JSON(fiber.Map{"error": "unauthorized"})
			return auth.Principal{}, agentfs.ResolvedSpace{}, false
		}
		ws := strings.Clone(strings.TrimSpace(c.Params("ws")))
		if ws == "" || !principalCanAccess(p, ws) {
			_ = c.Status(http.StatusNotFound).JSON(fiber.Map{"error": "workspace_not_found"})
			return auth.Principal{}, agentfs.ResolvedSpace{}, false
		}
		c.Locals("audit.workspace_id", ws)
		scope := strings.TrimSpace(c.Query("scope", "user"))
		tpl := "user/{user_id}"
		wiID := ""
		switch scope {
		case "", "user":
			tpl = "user/{user_id}"
		case "shared":
			tpl = "shared"
		case "workitem":
			tpl = "workitem/{work_item_id}"
			wiID = strings.TrimSpace(c.Query("work_item_id"))
			if wiID == "" {
				_ = c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "work_item_id_required"})
				return auth.Principal{}, agentfs.ResolvedSpace{}, false
			}
			// Verify work_item_id belongs to ws (fail closed when no lookup is wired)
			// and enforce AG-22 deny rules on the work item's owning factory.
			var factoryID string
			found := false
			if d.WorkItemLookup != nil {
				var lerr error
				factoryID, found, lerr = d.WorkItemLookup(c.Context(), ws, wiID)
				if lerr != nil {
					_ = c.Status(http.StatusServiceUnavailable).JSON(fiber.Map{"error": "unavailable"})
					return auth.Principal{}, agentfs.ResolvedSpace{}, false
				}
			} else if ResourceOwnerHook != nil {
				owner, oerr := ResourceOwnerHook(c.Context(), "work-item", wiID)
				if oerr != nil {
					_ = c.Status(http.StatusServiceUnavailable).JSON(fiber.Map{"error": "unavailable"})
					return auth.Principal{}, agentfs.ResolvedSpace{}, false
				}
				if owner.WorkspaceID == ws {
					factoryID = owner.FactoryID
					found = true
				}
			}
			if !found {
				_ = c.Status(http.StatusNotFound).JSON(fiber.Map{"error": "work_item_not_found"})
				return auth.Principal{}, agentfs.ResolvedSpace{}, false
			}
			action := "write"
			if m := c.Method(); m == fiber.MethodGet || m == fiber.MethodHead {
				action = "read"
			}
			if DefaultPolicyEngine != nil && factoryID != "" &&
				!DefaultPolicyEngine.CheckResource(p, ws, "factory", factoryID, action).Allowed {
				_ = c.Status(http.StatusNotFound).JSON(fiber.Map{"error": "not_found"})
				return auth.Principal{}, agentfs.ResolvedSpace{}, false
			}
		default:
			_ = c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "invalid_scope"})
			return auth.Principal{}, agentfs.ResolvedSpace{}, false
		}
		rs, err := agentfs.ResolveNamespace(tpl, agentfs.Identity{
			Principal:  p,
			Workspace:  ws,
			WorkItemID: wiID,
		}, strings.TrimSpace(c.Query("owner")), agentfs.AccessOptions{})
		if err != nil {
			st, body := agentFSError(err)
			_ = c.Status(st).JSON(body)
			return auth.Principal{}, agentfs.ResolvedSpace{}, false
		}
		return p, rs, true
	}

	const base = "/workspaces/:ws/agent-files"
	api.Get(base, func(c fiber.Ctx) error {
		_, rs, ok := resolve(c)
		if !ok {
			return nil
		}
		items, err := d.Store.List(c.Context(), rs)
		if err != nil {
			st, body := agentFSError(err)
			return c.Status(st).JSON(body)
		}
		return c.JSON(fiber.Map{"namespace": rs.Space.Owner, "items": items})
	})

	api.Get(base+"/file", func(c fiber.Ctx) error {
		_, rs, ok := resolve(c)
		if !ok {
			return nil
		}
		revNum, _ := strconv.Atoi(c.Query("revision", "0"))
		rev, err := d.Store.Read(c.Context(), rs, c.Query("path"), revNum)
		if err != nil {
			st, body := agentFSError(err)
			return c.Status(st).JSON(body)
		}
		return c.JSON(fiber.Map{"file": rev})
	})

	api.Put(base+"/file", func(c fiber.Ctx) error {
		p, rs, ok := resolve(c)
		if !ok {
			return nil
		}
		var body struct {
			Path    string `json:"path"`
			Base    int    `json:"base_revision"`
			Content string `json:"content"`
			Comment string `json:"comment"`
		}
		if err := c.Bind().Body(&body); err != nil {
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "invalid_body"})
		}
		rev, err := d.Store.Write(c.Context(), rs, pages.Change{
			Path: body.Path, Base: body.Base, Content: body.Content, Author: p.ID, Comment: body.Comment,
		})
		if err != nil {
			st, m := agentFSError(err)
			return c.Status(st).JSON(m)
		}
		if d.Ledger != nil {
			if _, aerr := d.Ledger.Append(c.Context(), audit.Event{
				OccurredAt: time.Now().UTC(), WorkspaceID: rs.Space.WorkspaceID,
				TaskID: "agentfs:" + rs.Space.Owner, PrincipalID: p.ID, RunID: p.RunID,
				Action: "agentfs.write", Outcome: "ok", Command: fmt.Sprintf("path=%s rev=%d", rev.Path, rev.Revision),
			}); aerr != nil {
				log.Printf("router: agentfs audit: %v", aerr)
			}
		}
		return c.JSON(fiber.Map{"file": rev})
	})

	api.Get(base+"/search", func(c fiber.Ctx) error {
		_, rs, ok := resolve(c)
		if !ok {
			return nil
		}
		hits, err := d.Store.Search(c.Context(), rs, c.Query("q"))
		if err != nil {
			st, body := agentFSError(err)
			return c.Status(st).JSON(body)
		}
		return c.JSON(fiber.Map{"hits": hits})
	})
}

// RegisterAgentFSMCPTools exposes fail-closed Postgres shared file tools (AG-09).
func RegisterAgentFSMCPTools(reg *MCPRegistry, d AgentFSDeps) {
	if reg == nil || d.Store.Pages.DB == nil {
		return
	}
	resolveMCP := func(ctx context.Context, workspaceID, scope, requestedOwner string) (auth.Principal, agentfs.ResolvedSpace, error) {
		p, ok := auth.PrincipalFromContext(ctx)
		if !ok || p.ID == "" {
			return auth.Principal{}, agentfs.ResolvedSpace{}, errMCPNotFound
		}
		ws := strings.TrimSpace(workspaceID)
		if ws == "" && len(p.Workspaces) > 0 {
			ws = p.Workspaces[0]
		}
		tpl := "user/{user_id}"
		if scope == "shared" {
			tpl = "shared"
		}
		rs, err := agentfs.ResolveNamespace(tpl, agentfs.Identity{Principal: p, Workspace: ws}, requestedOwner, agentfs.AccessOptions{})
		if err != nil {
			st, body := agentFSError(err)
			return auth.Principal{}, agentfs.ResolvedSpace{}, &mcpToolError{status: st, body: body}
		}
		return p, rs, nil
	}

	reg.Register(MCPTool{
		Name:        "aegis_files_list",
		Description: "List Markdown files in the caller's verified Postgres AgentFS namespace (shared or per-user).",
		InputSchema: rawSchema(`{"type":"object","properties":{"workspace_id":{"type":"string"},"scope":{"type":"string","enum":["user","shared"]},"owner":{"type":"string"}}}`),
	}, func(ctx context.Context, raw json.RawMessage) (any, error) {
		var a struct {
			WorkspaceID string `json:"workspace_id"`
			Scope       string `json:"scope"`
			Owner       string `json:"owner"`
		}
		if err := mcpArgs(raw, &a); err != nil {
			return nil, err
		}
		_, rs, err := resolveMCP(ctx, a.WorkspaceID, a.Scope, a.Owner)
		if err != nil {
			return nil, err
		}
		items, err := d.Store.List(ctx, rs)
		if err != nil {
			st, body := agentFSError(err)
			return nil, &mcpToolError{status: st, body: body}
		}
		return fiber.Map{"namespace": rs.Space.Owner, "files": items}, nil
	}, false)

	reg.Register(MCPTool{
		Name:        "aegis_files_read",
		Description: "Read a file from the caller's verified Postgres AgentFS namespace.",
		InputSchema: rawSchema(`{"type":"object","properties":{"workspace_id":{"type":"string"},"scope":{"type":"string","enum":["user","shared"]},"owner":{"type":"string"},"path":{"type":"string"},"revision":{"type":"integer","minimum":0}},"required":["path"]}`),
	}, func(ctx context.Context, raw json.RawMessage) (any, error) {
		var a struct {
			WorkspaceID string `json:"workspace_id"`
			Scope       string `json:"scope"`
			Owner       string `json:"owner"`
			Path        string `json:"path"`
			Revision    int    `json:"revision"`
		}
		if err := mcpArgs(raw, &a); err != nil {
			return nil, err
		}
		_, rs, err := resolveMCP(ctx, a.WorkspaceID, a.Scope, a.Owner)
		if err != nil {
			return nil, err
		}
		rev, err := d.Store.Read(ctx, rs, a.Path, a.Revision)
		if err != nil {
			st, body := agentFSError(err)
			return nil, &mcpToolError{status: st, body: body}
		}
		return fiber.Map{"file": rev}, nil
	}, false)

	reg.Register(MCPTool{
		Name:        "aegis_files_write",
		Description: "Write a versioned Markdown file to the caller's verified Postgres AgentFS namespace (optimistic concurrency, secret guard, quotas).",
		InputSchema: rawSchema(`{"type":"object","properties":{"workspace_id":{"type":"string"},"scope":{"type":"string","enum":["user","shared"]},"owner":{"type":"string"},"path":{"type":"string"},"base_revision":{"type":"integer","minimum":0},"content":{"type":"string"},"comment":{"type":"string"}},"required":["path","base_revision","content"]}`),
	}, func(ctx context.Context, raw json.RawMessage) (any, error) {
		var a struct {
			WorkspaceID string `json:"workspace_id"`
			Scope       string `json:"scope"`
			Owner       string `json:"owner"`
			Path        string `json:"path"`
			Base        int    `json:"base_revision"`
			Content     string `json:"content"`
			Comment     string `json:"comment"`
		}
		if err := mcpArgs(raw, &a); err != nil {
			return nil, err
		}
		p, rs, err := resolveMCP(ctx, a.WorkspaceID, a.Scope, a.Owner)
		if err != nil {
			return nil, err
		}
		rev, err := d.Store.Write(ctx, rs, pages.Change{
			Path: a.Path, Base: a.Base, Content: a.Content, Author: p.ID, Comment: a.Comment,
		})
		if err != nil {
			st, body := agentFSError(err)
			return nil, &mcpToolError{status: st, body: body}
		}
		return fiber.Map{"file": rev}, nil
	}, false)
}
