package router

import (
	"log"
	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/authz"
	"github.com/aegis/aegis/internal/capability"
	"github.com/aegis/aegis/internal/cluster"
	"github.com/gofiber/fiber/v3"
)

// defaultWorkspaceID is the workspace a run without an explicit one belongs to
// (the same fallback the steer subject uses).
const defaultWorkspaceID = "ws_default"

// canAccessWorkspace reports whether the caller may see and control runs in
// workspaceID: members of the workspace, and admins for every workspace.
func canAccessWorkspace(c fiber.Ctx, workspaceID string) bool {
	p, ok := auth.PrincipalFrom(c)
	return ok && principalCanAccess(p, workspaceID)
}

// principalCanAccess is canAccessWorkspace for a caller already verified.
func principalCanAccess(p auth.Principal, workspaceID string) bool {
	if workspaceID == "" {
		workspaceID = defaultWorkspaceID
	}
	return authz.HasAdminFlag(p) || p.HasWorkspaceAccess(workspaceID)
}

// canAccessRun is canAccessWorkspace for a run ID. A run whose workspace cannot
// be determined (unknown run, or no store) is accessible to admins only.
//
// Callers must answer a refusal exactly like an unknown run, so that run IDs of
// other workspaces cannot be probed.
func canAccessRun(c fiber.Ctx, runs cluster.RunStore, runID string) bool {
	if runs != nil {
		if rec, ok := runs.Record(runID); ok {
			return canAccessWorkspace(c, rec.WorkspaceID)
		}
	}
	p, ok := auth.PrincipalFrom(c)
	return ok && authz.HasAdminFlag(p)
}

// canAccessRuns requires access to every record. Runs of one task normally
// share a workspace, but the task ID is chosen by the dispatching caller, so
// one accessible run must not open the others.
func canAccessRuns(c fiber.Ctx, recs []cluster.RunRecord) bool {
	p, ok := auth.PrincipalFrom(c)
	return len(recs) == 0 || (ok && principalCanAccessAll(p, recs))
}

func principalCanAccessAll(p auth.Principal, recs []cluster.RunRecord) bool {
	for _, rec := range recs {
		if !principalCanAccess(p, rec.WorkspaceID) {
			return false
		}
	}
	return true
}

// accessibleRuns keeps the records the caller may see, preserving order.
// DefaultPolicyEngine is the optional AG-22 deny-overrides policy engine used
// to carve denied resources out of factory and run list endpoints.
var DefaultPolicyEngine authz.PolicyEngine

func accessibleRuns(c fiber.Ctx, recs []cluster.RunRecord) []cluster.RunRecord {
	p, hasP := auth.PrincipalFrom(c)
	out := make([]cluster.RunRecord, 0, len(recs))
	// A run of a denied factory is denied too.
	var factories map[string]string
	if hasP && DefaultPolicyEngine != nil && RunFactoriesHook != nil && len(recs) > 0 {
		ids := make([]string, len(recs))
		for i, rec := range recs {
			ids[i] = rec.RunID
		}
		var err error
		if factories, err = RunFactoriesHook(c.Context(), ids); err != nil {
			log.Printf("router: factories of runs cannot be read, listing none: %v", err)
			return out
		}
	}
	for _, rec := range recs {
		if hasP && !factoryReadable(p, rec.WorkspaceID, factories[rec.RunID]) {
			continue
		}
		if !canAccessWorkspace(c, rec.WorkspaceID) {
			continue
		}
		if hasP && DefaultPolicyEngine != nil {
			dec := DefaultPolicyEngine.CheckResource(p, rec.WorkspaceID, "run", rec.RunID, "read")
			if !dec.Allowed {
				continue
			}
		}
		out = append(out, rec)
	}
	return out
}

// accessibleApprovals keeps the approvals the caller may see, preserving order.
func accessibleApprovals(c fiber.Ctx, items []capability.Approval) []capability.Approval {
	out := make([]capability.Approval, 0, len(items))
	for _, a := range items {
		if canAccessWorkspace(c, a.WorkspaceID) {
			out = append(out, a)
		}
	}
	return out
}
