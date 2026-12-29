package router

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/authz"
	"github.com/gofiber/fiber/v3"
)

// ResourceOwner says which workspace and factory a resource belongs to.
type ResourceOwner struct{ WorkspaceID, FactoryID string }

// ResourceOwnerHook resolves a resource named in a request. kind is one of
// "factory", "work-item", "artifact", "improvement", "benchmark-run", "run".
// An unknown resource has the zero owner: the handler answers for it.
var ResourceOwnerHook func(ctx context.Context, kind, id string) (ResourceOwner, error)

// RunFactoriesHook returns the factory of each run that a factory started.
var RunFactoriesHook func(ctx context.Context, runIDs []string) (map[string]string, error)

// resourceKinds maps the path segment before an id to the kind of the resource.
var resourceKinds = map[string]string{
	"factories": "factory", "work-items": "work-item", "artifacts": "artifact",
	"improvements": "improvement", "runs": "run",
}

// resourceOfPath finds the resource that a path below /api/v1 names.
func resourceOfPath(path []string) (kind, id string) {
	switch {
	case len(path) >= 4 && path[0] == "workspaces" && path[2] == "factories":
		return "factory", path[3]
	case len(path) >= 3 && path[0] == "benchmarks" && path[1] == "runs":
		return "benchmark-run", path[2]
	case len(path) >= 2 && resourceKinds[path[0]] != "" && path[1] != "export-zip" && path[1] != "search":
		return resourceKinds[path[0]], path[1]
	}
	return "", ""
}

// policyDenies reports whether a deny rule keeps p from action on a resource:
// a rule for the resource itself, or for the factory it belongs to.
func policyDenies(ctx context.Context, p auth.Principal, kind, id, action string) (bool, error) {
	if DefaultPolicyEngine == nil || ResourceOwnerHook == nil || id == "" {
		return false, nil
	}
	owner, err := ResourceOwnerHook(ctx, kind, id)
	if err != nil {
		return false, err
	}
	if owner.WorkspaceID == "" {
		return false, nil
	}
	if kind == "run" && !DefaultPolicyEngine.CheckResource(p, owner.WorkspaceID, "run", id, action).Allowed {
		return true, nil
	}
	return owner.FactoryID != "" &&
		!DefaultPolicyEngine.CheckResource(p, owner.WorkspaceID, "factory", owner.FactoryID, action).Allowed, nil
}

// requireResourceAllowed applies the deny rules to every /api/v1 route that
// names a factory, or something that belongs to one. It answers like an unknown
// resource, so that a denied id cannot be probed.
func requireResourceAllowed(c fiber.Ctx) error {
	p, ok := auth.PrincipalFrom(c)
	if !ok || DefaultPolicyEngine == nil {
		return c.Next()
	}
	action := "write"
	if m := c.Method(); m == fiber.MethodGet || m == fiber.MethodHead {
		action = "read"
	}
	path := strings.Split(strings.Trim(strings.TrimPrefix(c.Path(), APIPrefix), "/"), "/")
	kind, id := resourceOfPath(path)
	targets := [][2]string{{kind, id}, {"factory", c.Query("factory_id")}}
	for _, t := range targets {
		denied, err := policyDenies(c.Context(), p, t[0], t[1], action)
		if err != nil {
			return c.Status(fiber.StatusServiceUnavailable).JSON(fiber.Map{"error": "unavailable"})
		}
		if denied {
			return c.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "not_found"})
		}
	}
	return c.Next()
}

// factoryReadable is for lists that mix several factories.
func factoryReadable(p auth.Principal, workspaceID, factoryID string) bool {
	return DefaultPolicyEngine == nil || factoryID == "" ||
		DefaultPolicyEngine.CheckResource(p, workspaceID, "factory", factoryID, "read").Allowed
}

// policyDeniesTool is requireResourceAllowed for an MCP tool.
func policyDeniesTool(ctx context.Context, p auth.Principal, readOnly bool, args []byte) (bool, error) {
	if DefaultPolicyEngine == nil {
		return false, nil
	}
	var on struct {
		FactoryID  string `json:"factory_id"`
		WorkItemID string `json:"work_item_id"`
		RunID      string `json:"run_id"`
	}
	if json.Unmarshal(args, &on) != nil {
		return false, nil // the tool rejects what it cannot read
	}
	action := "write"
	if readOnly {
		action = "read"
	}
	for _, t := range [][2]string{{"factory", on.FactoryID}, {"work-item", on.WorkItemID}, {"run", on.RunID}} {
		denied, err := policyDenies(ctx, p, t[0], t[1], action)
		if err != nil || denied {
			return denied, err
		}
	}
	return false, nil
}

// readOnlyTool reports whether a tool only reads, by the name it has.
func readOnlyTool(name string) bool {
	for _, mark := range []string{"_get", "_list", "_search", "_read", "_query", "_metrics", "_validate", "_await"} {
		if strings.Contains(name, mark) {
			return true
		}
	}
	return false
}

// AuthzRule is one stored deny rule.
type AuthzRule struct {
	ID           string    `json:"id"`
	WorkspaceID  string    `json:"workspace_id"`
	Subject      string    `json:"subject"`
	ResourceType string    `json:"resource_type"`
	ResourceID   string    `json:"resource_id"`
	Action       string    `json:"action"`
	CreatedBy    string    `json:"created_by"`
	CreatedAt    time.Time `json:"created_at"`
}

// ScopeRule is the rule as the engine reads it.
func (r AuthzRule) ScopeRule() authz.ScopeRule {
	return authz.ScopeRule{Subject: r.Subject, WorkspaceID: r.WorkspaceID, ResourceType: r.ResourceType,
		ResourceID: r.ResourceID, Action: r.Action, Effect: authz.EffectDeny}
}

// ErrAuthzRuleNotFound marks a rule that the workspace does not have.
var ErrAuthzRuleNotFound = errors.New("rule_not_found")

// AuthzRuleStore keeps the deny rules of all gateways.
type AuthzRuleStore interface {
	ListRules(ctx context.Context, workspaceID string) ([]AuthzRule, error)
	AddRule(ctx context.Context, r AuthzRule) (AuthzRule, error)
	DeleteRule(ctx context.Context, workspaceID, id string) error
}

// RegisterAuthzRuleRoutes mounts the management of deny rules. They ask for the
// admin flag and no rule applies to them, so nobody can lock out the admins.
// changed applies the rules at once on this gateway.
func RegisterAuthzRuleRoutes(api fiber.Router, store AuthzRuleStore, mode func() string, changed func(context.Context)) {
	if api == nil || store == nil {
		return
	}
	fail := func(c fiber.Ctx, status int, code string) error {
		return c.Status(status).JSON(fiber.Map{"error": code})
	}
	// Require a human admin with explicit access to the target workspace so a
	// scoped admin cannot read/mutate deny rules in another tenant, and an
	// agent carrying an admin flag cannot delete deny rules blocking itself.
	requireRuleAdmin := func(c fiber.Ctx) (auth.Principal, string, bool) {
		p, ok := auth.PrincipalFrom(c)
		if !ok || p.ID == "" {
			_ = fail(c, fiber.StatusUnauthorized, "unauthorized")
			return auth.Principal{}, "", false
		}
		if p.Kind != auth.KindHuman {
			_ = fail(c, fiber.StatusForbidden, "human_required")
			return auth.Principal{}, "", false
		}
		ws := strings.Clone(strings.TrimSpace(c.Params("ws")))
		if ws == "" || !p.HasWorkspaceAccess(ws) {
			_ = fail(c, fiber.StatusNotFound, "workspace_not_found")
			return auth.Principal{}, "", false
		}
		c.Locals("audit.workspace_id", ws)
		return p, ws, true
	}
	const route = "/workspaces/:ws/authz/rules"
	api.Get(route, authz.RequireAdminFlag, func(c fiber.Ctx) error {
		_, ws, ok := requireRuleAdmin(c)
		if !ok {
			return nil
		}
		rules, err := store.ListRules(c.Context(), ws)
		if err != nil {
			return fail(c, fiber.StatusServiceUnavailable, "unavailable")
		}
		if rules == nil {
			rules = []AuthzRule{}
		}
		return c.JSON(fiber.Map{"items": rules, "mode": mode()})
	})
	api.Post(route, authz.RequireAdminFlag, func(c fiber.Ctx) error {
		p, ws, ok := requireRuleAdmin(c)
		if !ok {
			return nil
		}
		var r AuthzRule
		if err := c.Bind().Body(&r); err != nil {
			return fail(c, fiber.StatusBadRequest, "bad_request")
		}
		r.Subject, r.ResourceID = strings.TrimSpace(r.Subject), strings.TrimSpace(r.ResourceID)
		if r.Subject == "" || r.ResourceID == "" || len(r.Subject) > 200 || len(r.ResourceID) > 200 ||
			!slices.Contains([]string{"factory", "run"}, r.ResourceType) ||
			!slices.Contains([]string{"read", "write", "*"}, r.Action) {
			return fail(c, fiber.StatusBadRequest, "invalid_rule")
		}
		var b [12]byte
		_, _ = rand.Read(b[:])
		r.ID, r.WorkspaceID, r.CreatedBy = "azr_"+hex.EncodeToString(b[:]), ws, p.ID
		saved, err := store.AddRule(c.Context(), r)
		if err != nil {
			return fail(c, fiber.StatusServiceUnavailable, "unavailable")
		}
		changed(c.Context())
		return c.Status(fiber.StatusCreated).JSON(fiber.Map{"rule": saved})
	})
	api.Delete(route+"/:rule", authz.RequireAdminFlag, func(c fiber.Ctx) error {
		_, ws, ok := requireRuleAdmin(c)
		if !ok {
			return nil
		}
		err := store.DeleteRule(c.Context(), ws, c.Params("rule"))
		if errors.Is(err, ErrAuthzRuleNotFound) {
			return fail(c, fiber.StatusNotFound, "rule_not_found")
		}
		if err != nil {
			return fail(c, fiber.StatusServiceUnavailable, "unavailable")
		}
		changed(c.Context())
		return c.SendStatus(fiber.StatusNoContent)
	})
}
