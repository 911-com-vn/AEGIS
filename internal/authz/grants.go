package authz

import (
	"fmt"
	"strings"
)

// PermissionDefinition describes one standardized fine-grained permission key.
type PermissionDefinition struct {
	Key              string `json:"key"`
	Group            string `json:"group"`
	Description      string `json:"description"`
	DefaultForAgent  bool   `json:"default_for_agent"`
	HighPrivilege    bool   `json:"high_privilege"`
}

// PermissionCatalog lists all standardized Paperclip -> AEGIS permission keys.
var PermissionCatalog = []PermissionDefinition{
	{Key: "members:manage", Group: "Org & IAM", Description: "Add, remove, or change roles of workspace members", HighPrivilege: true},
	{Key: "teams:manage", Group: "Org & IAM", Description: "Create, archive, and manage team memberships", HighPrivilege: true},
	{Key: "invites:manage", Group: "Org & IAM", Description: "Create and revoke workspace invite links", HighPrivilege: true},
	{Key: "joins:approve", Group: "Org & IAM", Description: "Approve or reject pending human/agent join requests", HighPrivilege: true},
	{Key: "permissions:manage", Group: "Org & IAM", Description: "Grant or revoke principal permissions and agent interaction guardrails", HighPrivilege: true},

	{Key: "factories:read", Group: "Factories & Skills", Description: "Inspect factories, definitions, and workers", DefaultForAgent: true},
	{Key: "factories:write", Group: "Factories & Skills", Description: "Create or modify factory definitions and snapshots"},
	{Key: "skills:create", Group: "Factories & Skills", Description: "Author new skills and save skill revisions", DefaultForAgent: true},
	{Key: "skills:restore", Group: "Factories & Skills", Description: "Restore previous skill versions"},

	{Key: "tasks:assign", Group: "Tasks & Runs", Description: "Assign work items to workspace principals", DefaultForAgent: true},
	{Key: "tasks:assign_scope", Group: "Tasks & Runs", Description: "Assign work items within reporting subtree scope", DefaultForAgent: true},
	{Key: "tasks:retry", Group: "Tasks & Runs", Description: "Trigger work item retry on behalf of granting human"},
	{Key: "tasks:approve_gate", Group: "Tasks & Runs", Description: "Approve or deny human review gates", HighPrivilege: true},

	{Key: "tools:use", Group: "Tools & Connectors", Description: "Invoke allowed MCP tools and connectors", DefaultForAgent: true},
	{Key: "tools:manage_connections", Group: "Tools & Connectors", Description: "Configure app and chat connector bindings"},
	{Key: "tools:admin", Group: "Tools & Connectors", Description: "Administer global tool policies and trust rules", HighPrivilege: true},

	{Key: "audit:read", Group: "Audit & Inbox", Description: "Read workspace audit ledger and agent activity", DefaultForAgent: true},
	{Key: "inbox:manage", Group: "Audit & Inbox", Description: "Manage operator inbox items within policy bounds", DefaultForAgent: true},
}

var validPermissionKeys = func() map[string]PermissionDefinition {
	m := make(map[string]PermissionDefinition, len(PermissionCatalog))
	for _, d := range PermissionCatalog {
		m[d.Key] = d
	}
	return m
}()

// IsKnownPermissionKey reports whether key exists in PermissionCatalog.
func IsKnownPermissionKey(key string) bool {
	_, ok := validPermissionKeys[strings.TrimSpace(key)]
	return ok
}

// ScopedGrant represents one principal_permission_grants row evaluated at runtime.
type ScopedGrant struct {
	PermissionKey string         `json:"permission_key"`
	Scope         map[string]any `json:"scope,omitempty"`
}

// PermissionEvalInput evaluates effective authority combining role defaults,
// explicit scoped grants, Responsible-User Intersection, and Low-Trust containment.
type PermissionEvalInput struct {
	IsAdmin                 bool
	PrincipalKind           string // human | agent
	WorkspaceRole           string // owner | admin | operator | viewer
	TrustTier               string // standard | low
	PermissionKey           string
	TargetFactoryID         string
	TargetTeamID            string
	Grants                  []ScopedGrant
	ResponsibleHumanAllowed *bool // non-nil when agent acts on behalf of a human
}

// PermissionEvalDecision explains why an authorization check passed or failed.
type PermissionEvalDecision struct {
	Allowed bool   `json:"allowed"`
	Reason  string `json:"reason"`
}

// EvaluateEffectivePermission enforces Paperclip's layered RBAC rules:
// 1. Low-trust containment blocks all high-privilege permissions even if granted.
// 2. Responsible-User Intersection: if an agent acts for a human who is NOT allowed, deny.
// 3. Admins and workspace owners/admins pass (unless blocked by step 1/2).
// 4. Explicit scoped grant matching PermissionKey and Scope (factory_ids / team_ids).
func EvaluateEffectivePermission(in PermissionEvalInput) PermissionEvalDecision {
	key := strings.TrimSpace(in.PermissionKey)
	def, known := validPermissionKeys[key]
	if !known {
		return PermissionEvalDecision{Allowed: false, Reason: "unknown_permission_key"}
	}
	if strings.TrimSpace(in.TrustTier) == "low" && def.HighPrivilege {
		return PermissionEvalDecision{Allowed: false, Reason: "low_trust_blocks_high_privilege"}
	}
	if in.PrincipalKind == "agent" && in.ResponsibleHumanAllowed != nil && !*in.ResponsibleHumanAllowed {
		return PermissionEvalDecision{Allowed: false, Reason: "responsible_human_denied"}
	}
	if in.IsAdmin || in.WorkspaceRole == "owner" || in.WorkspaceRole == "admin" {
		return PermissionEvalDecision{Allowed: true, Reason: "role_or_admin"}
	}
	for _, g := range in.Grants {
		if g.PermissionKey != key {
			continue
		}
		if scopeAllows(g.Scope, in.TargetFactoryID, in.TargetTeamID) {
			return PermissionEvalDecision{Allowed: true, Reason: "explicit_grant"}
		}
		return PermissionEvalDecision{Allowed: false, Reason: "grant_scope_mismatch"}
	}
	return PermissionEvalDecision{Allowed: false, Reason: "missing_grant"}
}

func scopeAllows(scope map[string]any, factoryID, teamID string) bool {
	if len(scope) == 0 {
		return true
	}
	if rawFacs, ok := scope["factory_ids"]; ok && factoryID != "" {
		if !stringSliceContains(rawFacs, factoryID) {
			return false
		}
	}
	if rawTeams, ok := scope["team_ids"]; ok && teamID != "" {
		if !stringSliceContains(rawTeams, teamID) {
			return false
		}
	}
	return true
}

func stringSliceContains(raw any, needle string) bool {
	switch v := raw.(type) {
	case []string:
		for _, s := range v {
			if s == needle {
				return true
			}
		}
	case []any:
		for _, item := range v {
			if s, ok := item.(string); ok && s == needle {
				return true
			}
		}
	}
	return false
}

// All 11 Agent-to-Agent interaction permission keys (Paperclip parity).
var InteractionPermissionKeys = []string{
	// Outgoing (6)
	"canAssignTasksToAgents",
	"canAssignTasksToHumans",
	"canMentionAgents",
	"canCommentOnOtherTasks",
	"canEditOtherTasks",
	"canConfigureOtherAgents",
	// Incoming (5)
	"canReceiveAssignmentsFromAgents",
	"canReceiveMentionsFromAgents",
	"canReceiveCommentsFromAgents",
	"canReceiveTaskEditsFromAgents",
	"canReceiveConfigurationChangesFromAgents",
}

var validInteractionKeySet = func() map[string]struct{} {
	m := make(map[string]struct{}, len(InteractionPermissionKeys))
	for _, k := range InteractionPermissionKeys {
		m[k] = struct{}{}
	}
	return m
}()

// ValidateInteractionOverrides ensures only known keys are present.
func ValidateInteractionOverrides(overrides map[string]bool) error {
	for k := range overrides {
		if _, ok := validInteractionKeySet[k]; !ok {
			return fmt.Errorf("unknown interaction permission key: %q", k)
		}
	}
	return nil
}

// EffectiveInteractionPermissions resolves sparse overrides into a full 11-key map (default true).
func EffectiveInteractionPermissions(overrides map[string]bool) map[string]bool {
	out := make(map[string]bool, len(InteractionPermissionKeys))
	for _, k := range InteractionPermissionKeys {
		if v, ok := overrides[k]; ok {
			out[k] = v
		} else {
			out[k] = true
		}
	}
	return out
}

// InteractionOp identifies one agent-to-agent operation checked bidirectionally.
type InteractionOp string

const (
	OpAssignAgent    InteractionOp = "assign_agent"
	OpAssignHuman    InteractionOp = "assign_human"
	OpMentionAgent   InteractionOp = "mention_agent"
	OpCommentTask    InteractionOp = "comment_task"
	OpEditTask       InteractionOp = "edit_task"
	OpConfigureAgent InteractionOp = "configure_agent"
)

// CheckAgentInteraction enforces Paperclip's bidirectional rule: BOTH sender outgoing
// and target incoming settings must be true (explicit false is never overridden).
func CheckAgentInteraction(senderOverrides, targetOverrides map[string]bool, op InteractionOp) (bool, string) {
	senderEff := EffectiveInteractionPermissions(senderOverrides)
	targetEff := EffectiveInteractionPermissions(targetOverrides)

	checkPair := func(outKey, inKey string) (bool, string) {
		if !senderEff[outKey] {
			return false, "sender_blocked:" + outKey
		}
		if inKey != "" && !targetEff[inKey] {
			return false, "target_blocked:" + inKey
		}
		return true, "allowed"
	}

	switch op {
	case OpAssignAgent:
		return checkPair("canAssignTasksToAgents", "canReceiveAssignmentsFromAgents")
	case OpAssignHuman:
		return checkPair("canAssignTasksToHumans", "")
	case OpMentionAgent:
		return checkPair("canMentionAgents", "canReceiveMentionsFromAgents")
	case OpCommentTask:
		return checkPair("canCommentOnOtherTasks", "canReceiveCommentsFromAgents")
	case OpEditTask:
		return checkPair("canEditOtherTasks", "canReceiveTaskEditsFromAgents")
	case OpConfigureAgent:
		return checkPair("canConfigureOtherAgents", "canReceiveConfigurationChangesFromAgents")
	default:
		return false, "unknown_interaction_op"
	}
}
