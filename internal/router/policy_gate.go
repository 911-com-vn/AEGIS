package router

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/aegis/aegis/internal/approval"
	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/capability"
)

// PolicyGate sits BEFORE the MCP tool dispatch (arch 10.5): it resolves a
// tool invocation to allow / ask / deny using the declarative permission
// policy (internal/approval/policy.go, adopted from Claude Managed Agents).
//
// Wiring semantics (F-learnings Task 1, plan 2026-09-14):
//   - gatewayd loads the policy from AEGIS_PERMISSIONS_PATH. When the env is
//     unset there is NO gate - the pre-existing behaviour (every MCP tool
//     runs ungated) is preserved exactly.
//   - When the env IS set, LoadPolicyConfig semantics apply: a missing or
//     empty file yields an empty policy, and Evaluate's fail-closed default
//     asks for EVERY tool. A deployment that opts in must write explicit
//     allow rules for the tools it trusts (see deploy/aegis_permissions.yaml).
//
// The gate never decides on its own authority: ask creates a real approval
// row through the F5 broker (the same ApprovalStore the REST endpoints use),
// deny refuses outright without offering a prompt, and only allow executes
// inline. The approval - not this policy - remains the system of record for
// what a human actually decided.
type PolicyGate struct {
	cfg      *approval.PolicyConfig
	store    ApprovalStore
	ledger   audit.Ledger
	notifier approval.Notifier
	now      func() time.Time
}

// NewPolicyGate builds the gate. cfg nil means unconfigured, i.e. allow-all.
// store may be nil while unconfigured; a configured ask with no store
// refuses loudly (503) rather than running the tool unasked.
func NewPolicyGate(cfg *approval.PolicyConfig, store ApprovalStore, ledger audit.Ledger, notifier approval.Notifier) *PolicyGate {
	return &PolicyGate{cfg: cfg, store: store, ledger: ledger, notifier: notifier, now: time.Now}
}

// Wrap resolves one MCP tool invocation. allowed=false carries the HTTP
// status and body that RegisterMCPToolRoutesWithPolicy returns to the caller.
func (g *PolicyGate) Wrap(tool string, args json.RawMessage) (bool, int, any) {
	if g == nil || g.cfg == nil {
		return true, 0, nil
	}
	switch g.cfg.Evaluate(tool, string(args)) {
	case approval.DecisionAllow:
		return true, 0, nil
	case approval.DecisionDeny:
		return false, 403, map[string]any{"error": "policy_deny", "tool": tool}
	default: // DecisionAsk - the fail-closed default for unmatched tools.
		a, err := g.createApproval(tool, args)
		if err != nil {
			// Fail closed: the policy says a human must decide and we cannot
			// even record the request. Refusing loudly beats running unasked.
			return false, 503, map[string]any{"error": "policy_ask_unavailable", "tool": tool, "detail": err.Error()}
		}
		if a.State == capability.ApprovalApproved {
			return true, 0, nil
		}
		return false, 202, map[string]any{"approval_id": a.ID, "state": string(a.State), "tool": tool}
	}
}

// createApproval records the pending human decision through the F5 broker.
func (g *PolicyGate) createApproval(tool string, args json.RawMessage) (capability.Approval, error) {
	var parsed struct {
		WorkspaceID string               `json:"workspace_id"`
		RiskClass   capability.RiskClass `json:"risk_class"`
		PrincipalID string               `json:"principal_id"`
	}
	_ = json.Unmarshal(args, &parsed)

	risk := parsed.RiskClass
	if !risk.Valid() {
		// A label, not a verdict: an unlabeled tool that falls to ask still
		// goes to a human decision (state=pending); write.shared is the
		// neutral, non-destructive default.
		risk = capability.RiskWriteShared
	}
	ws := parsed.WorkspaceID
	if ws == "" {
		ws = "ws_default"
	}
	principal := parsed.PrincipalID
	if principal == "" {
		principal = "mcp_unattributed"
	}

	now := g.now()
	a := capability.Approval{
		// newULID keeps approval ids in the same scheme as run_/tsk_/evt_ and
		// avoids the Nanosecond-clock collision window of apr_<unixnano>.
		ID:          "apr_" + newULID(),
		TaskID:      "mcp:" + tool,
		PrincipalID: principal,
		AuthorityChain: authorityChain(context.Background(), principal, ws),
		WorkspaceID: ws,
		Action:      "mcp.tool",
		RiskClass:   risk,
		Payload:     map[string]any{"tool": tool, "args": string(args)},
		State:       capability.ApprovalPending,
		CreatedAt:   now,
		ExpiresAt:   now.Add(time.Hour),
	}
	if g.store == nil {
		return capability.Approval{}, fmt.Errorf("no approval store configured for the policy gate")
	}
	if err := g.store.Create(context.Background(), a); err != nil {
		return capability.Approval{}, fmt.Errorf("store approval: %w", err)
	}
	// F17-Δ6 #22: per-agent auto-approve policy applies only to low-risk
	// operations (read / write.local) so S4/S7 human control holds on
	// write.shared and destructive actions.
	if ApprovalAutoPolicyHook != nil && RiskRank(a.RiskClass) < RiskRank(capability.RiskWriteShared) && ApprovalAutoPolicyHook(context.Background(), a.PrincipalID, a.RiskClass) {
		if err := a.Approve("system:auto-policy", "agent auto-approve policy", context.Background()); err == nil {
			if uerr := g.store.Update(context.Background(), a); uerr == nil {
				if ApprovalCardHook != nil {
					ApprovalCardHook(context.Background(), a, "resolved")
				}
				if g.ledger != nil {
					_, _ = g.ledger.Append(context.Background(), auditEventFor(a, "approval.auto_approve", a.PrincipalID))
				}
				return a, nil
			}
		}
	}
	if ApprovalCardHook != nil {
		ApprovalCardHook(context.Background(), a, "open")
	}
	if g.ledger != nil {
		_, _ = g.ledger.Append(context.Background(), auditEventFor(a, "approval.create", a.PrincipalID))
	}
	if g.notifier != nil {
		if b, err := json.Marshal(a); err == nil {
			// Best-effort: notification failure must not fail the gate - the
			// escalation worker is the guaranteed channel (sec 9 escalation).
			_ = g.notifier.Send(context.Background(), a.WorkspaceID, "approval.create", b)
		}
	}
	return a, nil
}
