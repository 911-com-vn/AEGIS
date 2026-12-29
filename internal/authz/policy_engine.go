package authz

import (
	"errors"
	"log"
	"os"
	"strings"
	"sync"

	"github.com/aegis/aegis/internal/auth"
)

const (
	EffectAllow = "allow"
	EffectDeny  = "deny"

	DenyModeEnforce = "enforce"
	DenyModeObserve = "observe"
)

// ErrLastAdminLockout is returned when removing or demoting an admin would
// leave zero active human administrators (AG-22).
var ErrLastAdminLockout = errors.New("cannot_remove_last_admin")

// ScopeRule binds one (resource_type, resource_id, action) policy entry with an
// explicit allow or deny effect. Deny always wins over allow (AG-22).
type ScopeRule struct {
	Subject      string `json:"subject,omitempty"` // principal ID, role name, or "*"
	WorkspaceID  string `json:"workspace_id,omitempty"`
	ResourceType string `json:"resource_type"` // e.g. "factory", "run", "*"
	ResourceID   string `json:"resource_id"`   // exact ID or "*"
	Action       string `json:"action"`        // e.g. "read", "write", "*"
	Effect       string `json:"effect"`        // "allow" | "deny"
}

// PolicyDecision is the outcome of a deny-overrides policy evaluation.
type PolicyDecision struct {
	Allowed  bool   `json:"allowed"`
	Denied   bool   `json:"denied"`
	Observed bool   `json:"observed,omitempty"` // true when deny matched in observe mode
	Reason   string `json:"reason"`
	Mode     string `json:"mode"`
}

// PolicyEngine is the pluggable authorization port (AG-22) supporting explicit
// allow/deny rules with deny-overrides and list-visibility carving.
type PolicyEngine interface {
	CheckResource(p auth.Principal, workspaceID, resourceType, resourceID, action string) PolicyDecision
	DeniedResourceIDs(p auth.Principal, workspaceID, resourceType, action string) map[string]struct{}
}

// NativePolicyEngine is the zero-dependency in-process PolicyEngine implementation.
type NativePolicyEngine struct {
	mu    sync.RWMutex
	mode  string // enforce (default) | observe
	rules []ScopeRule
}

// NewNativePolicyEngine builds a PolicyEngine. Mode defaults to AEGIS_AUTHZ_DENY_MODE
// or "enforce" when unset.
func NewNativePolicyEngine(mode string) *NativePolicyEngine {
	m := normalizeDenyMode(mode)
	if m == "" {
		m = normalizeDenyMode(os.Getenv("AEGIS_AUTHZ_DENY_MODE"))
	}
	if m == "" {
		m = DenyModeEnforce
	}
	return &NativePolicyEngine{mode: m}
}

func normalizeDenyMode(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case DenyModeObserve, "warn":
		return DenyModeObserve
	case DenyModeEnforce:
		return DenyModeEnforce
	default:
		return ""
	}
}

// SetMode switches between "observe" (log-only rollout) and "enforce".
func (e *NativePolicyEngine) SetMode(mode string) {
	if m := normalizeDenyMode(mode); m != "" {
		e.mu.Lock()
		e.mode = m
		e.mu.Unlock()
	}
}

// Mode returns the active enforcement mode ("enforce" or "observe").
func (e *NativePolicyEngine) Mode() string {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.mode
}

// AddRule appends a rule to the engine. Invalid effects default fail-closed to deny.
func (e *NativePolicyEngine) AddRule(r ScopeRule) {
	r.ResourceType = strings.ToLower(strings.TrimSpace(r.ResourceType))
	r.ResourceID = strings.TrimSpace(r.ResourceID)
	r.Action = strings.ToLower(strings.TrimSpace(r.Action))
	r.Effect = strings.ToLower(strings.TrimSpace(r.Effect))
	if r.Effect != EffectAllow && r.Effect != EffectDeny {
		r.Effect = EffectDeny
	}
	if r.ResourceType == "" {
		r.ResourceType = "*"
	}
	if r.ResourceID == "" {
		r.ResourceID = "*"
	}
	if r.Action == "" {
		r.Action = "*"
	}
	e.mu.Lock()
	e.rules = append(e.rules, r)
	e.mu.Unlock()
}

// SetRules replaces all rules at once: no request sees a half loaded set.
func (e *NativePolicyEngine) SetRules(rules []ScopeRule) {
	next := &NativePolicyEngine{}
	for _, r := range rules {
		next.AddRule(r)
	}
	e.mu.Lock()
	e.rules = next.rules
	e.mu.Unlock()
}

// CheckResource evaluates deny-overrides for (p, workspaceID, resourceType, resourceID, action).
// Explicit deny ALWAYS beats allow (including wildcards). In "observe" mode,
// denials are logged and flagged with Observed=true while allowing rollout inspection.
func (e *NativePolicyEngine) CheckResource(p auth.Principal, workspaceID, resourceType, resourceID, action string) PolicyDecision {
	e.mu.RLock()
	mode := e.mode
	rules := append([]ScopeRule(nil), e.rules...)
	e.mu.RUnlock()

	rt := strings.ToLower(strings.TrimSpace(resourceType))
	rid := strings.TrimSpace(resourceID)
	act := strings.ToLower(strings.TrimSpace(action))

	explicitAllow := false
	explicitDeny := false
	for _, r := range rules {
		if !ruleMatchesPrincipal(r, p) {
			continue
		}
		if r.WorkspaceID != "" && r.WorkspaceID != "*" && r.WorkspaceID != workspaceID {
			continue
		}
		if r.ResourceType != "*" && r.ResourceType != rt {
			continue
		}
		if r.Action != "*" && r.Action != act {
			continue
		}
		if r.ResourceID != "*" && r.ResourceID != rid {
			continue
		}
		if r.Effect == EffectDeny {
			explicitDeny = true
		} else if r.Effect == EffectAllow {
			explicitAllow = true
		}
	}

	if explicitDeny {
		if mode == DenyModeObserve {
			log.Printf("authz: OBSERVE deny principal=%s ws=%s resource=%s:%s action=%s", p.ID, workspaceID, rt, rid, act)
			return PolicyDecision{Allowed: true, Denied: true, Observed: true, Reason: "deny_observed", Mode: mode}
		}
		return PolicyDecision{Allowed: false, Denied: true, Reason: "explicit_deny", Mode: mode}
	}
	if explicitAllow {
		return PolicyDecision{Allowed: true, Reason: "explicit_allow", Mode: mode}
	}
	return PolicyDecision{Allowed: true, Reason: "no_deny_rule", Mode: mode}
}

// DeniedResourceIDs returns the set of resource IDs explicitly denied for p.
// "*" in the returned set means every resource of that type is denied.
// In "observe" mode, returns an empty set (logging once) so rollout stays non-breaking.
func (e *NativePolicyEngine) DeniedResourceIDs(p auth.Principal, workspaceID, resourceType, action string) map[string]struct{} {
	e.mu.RLock()
	mode := e.mode
	rules := append([]ScopeRule(nil), e.rules...)
	e.mu.RUnlock()

	rt := strings.ToLower(strings.TrimSpace(resourceType))
	act := strings.ToLower(strings.TrimSpace(action))
	denied := map[string]struct{}{}
	for _, r := range rules {
		if r.Effect != EffectDeny {
			continue
		}
		if !ruleMatchesPrincipal(r, p) {
			continue
		}
		if r.WorkspaceID != "" && r.WorkspaceID != "*" && r.WorkspaceID != workspaceID {
			continue
		}
		if r.ResourceType != "*" && r.ResourceType != rt {
			continue
		}
		if r.Action != "*" && r.Action != act {
			continue
		}
		denied[r.ResourceID] = struct{}{}
	}
	if len(denied) > 0 && mode == DenyModeObserve {
		log.Printf("authz: OBSERVE list carve principal=%s ws=%s resource=%s action=%s denied_count=%d", p.ID, workspaceID, rt, act, len(denied))
		return map[string]struct{}{}
	}
	return denied
}

// FilterDenied carves any denied resource IDs (or all when "*" is denied) out
// of a list slice so denied resources never leak in LIST endpoints (AG-22).
func FilterDenied[T any](items []T, idOf func(T) string, denied map[string]struct{}) []T {
	if len(denied) == 0 || len(items) == 0 {
		return items
	}
	if _, all := denied["*"]; all {
		return []T{}
	}
	out := make([]T, 0, len(items))
	for _, item := range items {
		if _, blocked := denied[idOf(item)]; blocked {
			continue
		}
		out = append(out, item)
	}
	return out
}

// CheckCanRemoveAdmin enforces the AG-22 admin-lockout guard: refuses removing,
// suspending, or demoting targetID if no other active human administrator remains.
func CheckCanRemoveAdmin(activeAdminIDs []string, targetID string) error {
	target := strings.TrimSpace(targetID)
	if target == "" {
		return nil
	}
	remaining := 0
	targetIsAdmin := false
	seen := map[string]struct{}{}
	for _, id := range activeAdminIDs {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		if id == target {
			targetIsAdmin = true
			continue
		}
		remaining++
	}
	if targetIsAdmin && remaining == 0 {
		return ErrLastAdminLockout
	}
	return nil
}

func ruleMatchesPrincipal(r ScopeRule, p auth.Principal) bool {
	subj := strings.TrimSpace(r.Subject)
	if subj == "" || subj == "*" {
		return true
	}
	if subj == p.ID {
		return true
	}
	if p.ServiceAccountID != "" && subj == p.ServiceAccountID {
		return true
	}
	// An agent in a run has no more access than whoever started it.
	if p.InitiatedBy != "" && subj == p.InitiatedBy {
		return true
	}
	for _, list := range [][]string{p.Flags, p.Groups} {
		for _, f := range list {
			if strings.TrimSpace(f) == subj {
				return true
			}
		}
	}
	return false
}
