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
	"unicode/utf8"

	"github.com/gofiber/fiber/v3"

	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/authz"
	"github.com/aegis/aegis/internal/pages"
	"github.com/aegis/aegis/internal/playbook"
)

// PlaybookDeps backs the playbook routes and tools.
type PlaybookDeps struct {
	Store     playbook.Store
	Factories FactoryStore
	Ledger    audit.Ledger
	// RunOrigin says for which factory a run works, "" for none, and whether it
	// is part of a benchmark.
	RunOrigin func(ctx context.Context, runID string) (factoryID string, benchmark bool, err error)
}

// playbookError maps an error to a status and body. ok is false for one that is
// not the caller's fault.
func playbookError(err error) (status int, body fiber.Map, ok bool) {
	var conflict *pages.ConflictError
	switch {
	case errors.As(err, &conflict):
		return http.StatusConflict, fiber.Map{"error": "revision_conflict", "current_revision": conflict.Current, "deleted": conflict.Deleted}, true
	case errors.Is(err, pages.ErrNotFound), errors.Is(err, playbook.ErrProposalNotFound):
		status = http.StatusNotFound
	case errors.Is(err, pages.ErrTooLarge):
		status = http.StatusRequestEntityTooLarge
	case errors.Is(err, pages.ErrSpaceFull), errors.Is(err, playbook.ErrDecided), errors.Is(err, playbook.ErrTooManyPending):
		status = http.StatusConflict
	case errors.Is(err, pages.ErrPath), errors.Is(err, pages.ErrContent), errors.Is(err, playbook.ErrWhy), errors.Is(err, playbook.ErrSecret):
		status = http.StatusBadRequest
	default:
		return http.StatusInternalServerError, fiber.Map{"error": "internal_error"}, false
	}
	return status, fiber.Map{"error": err.Error()}, true
}

func (d PlaybookDeps) audit(ctx context.Context, sp pages.Space, p auth.Principal, action, command string) {
	if d.Ledger == nil {
		return
	}
	task := "ws:" + sp.WorkspaceID
	if sp.Owner != "" {
		task = "fac:" + sp.Owner
	}
	if _, err := d.Ledger.Append(ctx, audit.Event{OccurredAt: time.Now().UTC(), WorkspaceID: sp.WorkspaceID, TaskID: task, RunID: p.RunID,
		PrincipalID: p.ID, Action: "playbook." + action, Outcome: "ok", Command: command}); err != nil {
		log.Printf("router: audit of playbook.%s: %v", action, err)
	}
}

// RegisterPlaybookRoutes mounts the playbooks of each factory and workspace.
// Whoever may see the factory or workspace may read them. Agents follow what
// they say, so only a person who is an admin changes them.
func RegisterPlaybookRoutes(api fiber.Router, d PlaybookDeps) {
	if api == nil || d.Factories == nil {
		return
	}
	// Each finds the space, and answers the request itself when it returns false.
	d.mountPlaybooks(api, "/factories/:id/playbooks", func(c fiber.Ctx, p auth.Principal) (pages.Space, bool, error) {
		f, err := d.Factories.GetFactory(c.Context(), strings.Clone(c.Params("id")))
		if err != nil || !principalCanAccess(p, f.WorkspaceID) {
			return pages.Space{}, false, c.Status(http.StatusNotFound).JSON(fiber.Map{"error": "factory_not_found"})
		}
		return playbook.Space(f.WorkspaceID, f.ID), true, nil
	})
	d.mountPlaybooks(api, "/workspaces/:ws/playbooks", func(c fiber.Ctx, p auth.Principal) (pages.Space, bool, error) {
		ws := strings.Clone(strings.TrimSpace(c.Params("ws")))
		if ws == "" || !principalCanAccess(p, ws) {
			return pages.Space{}, false, c.Status(http.StatusNotFound).JSON(fiber.Map{"error": "workspace_not_found"})
		}
		return playbook.Space(ws, ""), true, nil
	})
}

func (d PlaybookDeps) mountPlaybooks(api fiber.Router, base string, space func(fiber.Ctx, auth.Principal) (pages.Space, bool, error)) {
	fail := func(c fiber.Ctx, err error) error {
		status, body, ok := playbookError(err)
		if !ok {
			log.Printf("router: playbooks: %v", err)
		}
		return c.Status(status).JSON(body)
	}
	canEdit := func(p auth.Principal) bool { return p.Kind == auth.KindHuman && authz.HasAdminFlag(p) }
	handle := func(edits bool, fn func(fiber.Ctx, auth.Principal, pages.Space) error) fiber.Handler {
		return func(c fiber.Ctx) error {
			p, ok := auth.PrincipalFrom(c)
			if !ok {
				return c.Status(http.StatusUnauthorized).JSON(fiber.Map{"error": "unauthorized"})
			}
			sp, ok, err := space(c, p)
			if !ok {
				return err
			}
			if edits && !canEdit(p) {
				return c.Status(http.StatusForbidden).JSON(fiber.Map{"error": "admin_required"})
			}
			if err := fn(c, p, sp); err != nil {
				return fail(c, err)
			}
			return nil
		}
	}
	number := func(c fiber.Ctx, key string) int {
		n, err := strconv.ParseInt(c.Query(key, "0"), 10, 32)
		if err != nil {
			return -1 // no such revision
		}
		return int(n)
	}
	type edit struct {
		Path     string `json:"path"`
		Base     int    `json:"base_revision"`
		Content  string `json:"content"`
		Comment  string `json:"comment"`
		Revision int    `json:"revision"` // to restore
	}
	change := func(action string, do func(ctx context.Context, sp pages.Space, e edit, c pages.Change) (pages.Revision, error)) fiber.Handler {
		return handle(true, func(c fiber.Ctx, p auth.Principal, sp pages.Space) error {
			var e edit
			if err := c.Bind().Body(&e); err != nil {
				return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "invalid_body"})
			}
			rev, err := do(c.Context(), sp, e, pages.Change{Path: e.Path, Content: e.Content, Base: e.Base, Author: p.ID, Comment: e.Comment})
			if err != nil {
				return err
			}
			d.audit(c.Context(), sp, p, action, fmt.Sprintf("path=%s revision=%d", rev.Path, rev.Revision))
			return c.JSON(fiber.Map{"page": rev})
		})
	}

	api.Get(base, handle(false, func(c fiber.Ctx, p auth.Principal, sp pages.Space) error {
		items, err := d.Store.List(c.Context(), sp)
		if err != nil {
			return err
		}
		return c.JSON(fiber.Map{"items": items, "can_edit": canEdit(p)})
	}))
	api.Get(base+"/page", handle(false, func(c fiber.Ctx, _ auth.Principal, sp pages.Space) error {
		rev, err := d.Store.Read(c.Context(), sp, c.Query("path"), number(c, "revision"))
		if err != nil {
			return err
		}
		return c.JSON(fiber.Map{"page": rev})
	}))
	api.Get(base+"/history", handle(false, func(c fiber.Ctx, _ auth.Principal, sp pages.Space) error {
		items, err := d.Store.History(c.Context(), sp, c.Query("path"))
		if err != nil {
			return err
		}
		return c.JSON(fiber.Map{"items": items})
	}))
	api.Get(base+"/diff", handle(false, func(c fiber.Ctx, _ auth.Principal, sp pages.Space) error {
		from, err := d.Store.Read(c.Context(), sp, c.Query("path"), number(c, "from"))
		if err != nil {
			return err
		}
		to, err := d.Store.Read(c.Context(), sp, c.Query("path"), number(c, "to"))
		if err != nil {
			return err
		}
		return c.JSON(fiber.Map{"from": from.Revision, "to": to.Revision, "lines": pages.Diff(from.Content, to.Content)})
	}))
	api.Put(base+"/page", change("page.write", func(ctx context.Context, sp pages.Space, _ edit, c pages.Change) (pages.Revision, error) {
		return d.Store.Write(ctx, sp, c)
	}))
	api.Delete(base+"/page", change("page.delete", func(ctx context.Context, sp pages.Space, _ edit, c pages.Change) (pages.Revision, error) {
		return d.Store.Delete(ctx, sp, c)
	}))
	api.Post(base+"/restore", change("page.restore", func(ctx context.Context, sp pages.Space, e edit, c pages.Change) (pages.Revision, error) {
		if e.Revision < 1 {
			return pages.Revision{}, pages.ErrNotFound
		}
		return d.Store.Restore(ctx, sp, c, e.Revision)
	}))

	api.Get(base+"/proposals", handle(false, func(c fiber.Ctx, _ auth.Principal, sp pages.Space) error {
		items, err := d.Store.Proposals(c.Context(), sp)
		if err != nil {
			return err
		}
		out := make([]fiber.Map, 0, len(items))
		for _, p := range items {
			// Against the page as it is now: that is what an approval changes.
			now, err := d.Store.Read(c.Context(), sp, p.Path, 0)
			if err != nil && !errors.Is(err, pages.ErrNotFound) {
				return err
			}
			out = append(out, fiber.Map{"proposal": p, "diff": pages.Diff(now.Content, p.Content)})
		}
		return c.JSON(fiber.Map{"items": out})
	}))
	api.Post(base+"/proposals/:proposal/approve", handle(true, func(c fiber.Ctx, p auth.Principal, sp pages.Space) error {
		var body struct {
			Base    *int    `json:"base_revision"`
			Content *string `json:"content"`
		}
		if len(c.Body()) > 0 {
			if err := c.Bind().Body(&body); err != nil {
				return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "invalid_body"})
			}
		}
		id := strings.Clone(c.Params("proposal"))
		rev, err := d.Store.Approve(c.Context(), sp, id, p.ID, body.Base, body.Content)
		if err != nil {
			return err
		}
		d.audit(c.Context(), sp, p, "proposal.approve", fmt.Sprintf("proposal=%s path=%s revision=%d", id, rev.Path, rev.Revision))
		return c.JSON(fiber.Map{"page": rev})
	}))
	api.Post(base+"/proposals/:proposal/refuse", handle(true, func(c fiber.Ctx, p auth.Principal, sp pages.Space) error {
		var body struct {
			Note string `json:"note"`
		}
		if len(c.Body()) > 0 {
			if err := c.Bind().Body(&body); err != nil || len(body.Note) > 2000 {
				return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "invalid_body"})
			}
		}
		id := strings.Clone(c.Params("proposal"))
		if err := d.Store.Refuse(c.Context(), sp, id, p.ID, strings.ReplaceAll(body.Note, "\x00", "")); err != nil {
			return err
		}
		d.audit(c.Context(), sp, p, "proposal.refuse", "proposal="+id)
		return c.JSON(fiber.Map{"id": id, "state": playbook.Refused})
	}))
}

// playbookPart is how much of a page one tool call returns, as JSON. The tool
// output is cut at ToolOutputMaxChars, which would break the JSON.
const playbookPart = 14_000

// RegisterPlaybookMCPTools adds aegis_playbook_read and aegis_playbook_propose.
// There is no tool that changes a page: a person approves the proposal.
func RegisterPlaybookMCPTools(reg *MCPRegistry, d PlaybookDeps) {
	if reg == nil || d.Factories == nil || d.RunOrigin == nil {
		return
	}
	type args struct {
		Scope     string `json:"scope"`
		FactoryID string `json:"factory_id"`
		Workspace string `json:"workspace_id"`
		Path      string `json:"path"`
		Offset    int    `json:"offset"`
		Base      int    `json:"base_revision"`
		Content   string `json:"content"`
		Why       string `json:"why"`
	}
	// spaces are the playbooks the caller can use: the factory's, if there is
	// one, and the workspace's. Inside a run the run decides, not the arguments.
	spaces := func(ctx context.Context, p auth.Principal, a args) (factory, workspace *pages.Space, err error) {
		if p.RunID != "" {
			own, benchmark, err := d.RunOrigin(ctx, p.RunID)
			if err != nil {
				log.Printf("router: playbooks of run %s: %v", p.RunID, err)
				return nil, nil, mcpFail(http.StatusServiceUnavailable, "the factory of this run is unknown")
			}
			if benchmark {
				return nil, nil, mcpFail(http.StatusForbidden, "a benchmark works without playbooks")
			}
			if own != "" {
				if a.FactoryID != "" && a.FactoryID != own {
					return nil, nil, errMCPNotFound
				}
				a.FactoryID = own
			}
		}
		if a.FactoryID != "" {
			f, err := d.Factories.GetFactory(ctx, a.FactoryID)
			if err != nil || !principalCanAccess(p, f.WorkspaceID) || (a.Workspace != "" && a.Workspace != f.WorkspaceID) {
				return nil, nil, errMCPNotFound
			}
			fs, ws := playbook.Space(f.WorkspaceID, f.ID), playbook.Space(f.WorkspaceID, "")
			return &fs, &ws, nil
		}
		if a.Workspace == "" && len(p.Workspaces) > 0 {
			a.Workspace = p.Workspaces[0]
		}
		if a.Workspace == "" || !principalCanAccess(p, a.Workspace) {
			return nil, nil, errMCPNotFound
		}
		ws := playbook.Space(a.Workspace, "")
		return nil, &ws, nil
	}
	type scoped struct {
		name  string
		space pages.Space
	}
	add := func(name, desc, schema string, fn func(ctx context.Context, p auth.Principal, a args, in []scoped) (any, error)) {
		reg.Register(MCPTool{Name: name, Description: desc, InputSchema: rawSchema(schema)}, func(ctx context.Context, raw json.RawMessage) (any, error) {
			p, ok := auth.PrincipalFromContext(ctx)
			if !ok || p.ID == "" {
				return nil, errMCPNotFound
			}
			var a args
			if err := mcpArgs(raw, &a); err != nil {
				return nil, err
			}
			factory, workspace, err := spaces(ctx, p, a)
			if err != nil {
				return nil, err
			}
			var in []scoped
			if factory != nil && a.Scope != "workspace" {
				in = append(in, scoped{"factory", *factory})
			}
			if a.Scope != "factory" {
				in = append(in, scoped{"workspace", *workspace})
			}
			if len(in) == 0 || (a.Scope != "" && a.Scope != in[0].name) {
				return nil, errMCPNotFound
			}
			out, err := fn(ctx, p, a, in)
			if err != nil {
				status, body, ok := playbookError(err)
				if !ok {
					log.Printf("router: %s: %v", name, err)
				}
				return nil, &mcpToolError{status: status, body: body}
			}
			return out, nil
		}, false)
	}

	const where = `"scope":{"type":"string","enum":["factory","workspace"]},"factory_id":{"type":"string","description":"Inside a factory run this is always its factory; leave it out"},"workspace_id":{"type":"string"}`
	add("aegis_playbook_read", "Read a playbook page: guidance that people of this workspace wrote or approved. Without a path, list the pages.",
		`{"type":"object","properties":{"path":{"type":"string"},"offset":{"type":"integer","minimum":0,"description":"next_offset of the call before, for a long page or list"},`+where+`}}`,
		func(ctx context.Context, _ auth.Principal, a args, in []scoped) (any, error) {
			if a.Path == "" {
				items, size, at := []fiber.Map{}, 0, 0
				for _, s := range in {
					all, err := d.Store.List(ctx, s.space)
					if err != nil {
						return nil, err
					}
					for _, pg := range all {
						if pg.Deleted {
							continue
						}
						if at++; at <= a.Offset {
							continue
						}
						item := fiber.Map{"scope": s.name, "path": pg.Path, "revision": pg.Revision, "title": pg.Title, "first_line": pg.FirstLine}
						b, _ := json.Marshal(item)
						if size += len(b) + 60; size > playbookPart { // 60: the indentation
							return fiber.Map{"pages": items, "next_offset": at - 1}, nil
						}
						items = append(items, item)
					}
				}
				return fiber.Map{"pages": items}, nil
			}
			for _, s := range in {
				rev, err := d.Store.Read(ctx, s.space, a.Path, 0)
				if errors.Is(err, pages.ErrNotFound) || (err == nil && rev.Deleted) {
					continue
				}
				if err != nil {
					return nil, err
				}
				text, next := part(rev.Content, a.Offset)
				out := fiber.Map{"scope": s.name, "path": rev.Path, "revision": rev.Revision, "content": text}
				if next > 0 {
					out["next_offset"] = next
				}
				return out, nil
			}
			return nil, pages.ErrNotFound
		})
	add("aegis_playbook_propose", "Propose a new text for a playbook page, or a new page. A person decides; until then nothing changes. Give the whole page.",
		`{"type":"object","properties":{"path":{"type":"string","description":"For example deploy/rollback.md"},"base_revision":{"type":"integer","minimum":0,"description":"The revision you read; 0 for a new page"},"content":{"type":"string"},"why":{"type":"string"},`+where+`},"required":["path","base_revision","content","why"]}`,
		func(ctx context.Context, p auth.Principal, a args, in []scoped) (any, error) {
			q, err := d.Store.Propose(ctx, in[0].space, playbook.Proposal{Path: a.Path, Base: a.Base, Content: a.Content, Why: a.Why, ProposedBy: p.ID, RunID: p.RunID})
			if err != nil {
				return nil, err
			}
			d.audit(ctx, in[0].space, p, "proposal.create", "proposal="+q.ID+" path="+q.Path)
			return fiber.Map{"proposal_id": q.ID, "scope": in[0].name, "path": q.Path, "state": q.State}, nil
		})
}

// part cuts a piece of a text that starts at offset. next is 0 at the end.
func part(text string, offset int) (piece string, next int) {
	offset = min(max(offset, 0), len(text))
	for offset < len(text) && !utf8.RuneStart(text[offset]) {
		offset++
	}
	end := min(len(text), offset+playbookPart)
	for {
		for end < len(text) && !utf8.RuneStart(text[end]) {
			end--
		}
		b, _ := json.Marshal(text[offset:end])
		if len(b) <= playbookPart+2 {
			break
		}
		end = offset + (end-offset)/2
	}
	if end < len(text) {
		next = end
	}
	return text[offset:end], next
}
