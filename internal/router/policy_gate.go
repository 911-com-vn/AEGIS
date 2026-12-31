package router

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/aegis/aegis/internal/approval"
	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/capability"
	"github.com/aegis/aegis/internal/decision"
)

// PolicyGate sits BEFORE the MCP tool dispatch (arch 10.5): it resolves a
// tool invocation to allow / ask / deny using the declarative permission
// policy (internal/approval/policy.go, adopted from Claude Managed Agents).
//
// gatewayd loads the policy from AEGIS_PERMISSIONS_PATH and falls back to
// approval.DefaultPolicyConfig. Any tool without a rule asks.
//
// ask answers 202 with an approval ID. After a human approves it, the caller
// repeats the call with that ID in ApprovalIDHeader and it runs once.
//
// The gate never decides on its own authority: ask creates a real approval
// row through the F5 broker (the same ApprovalStore the REST endpoints use),
// deny refuses outright without offering a prompt, and only allow executes
// inline. The approval - not this policy - remains the system of record for
// what a human actually decided.
type PolicyGate struct {
	cfg                *approval.PolicyConfig
	store              ApprovalStore
	ledger             audit.Ledger
	notifier           approval.Notifier
	now                func() time.Time
	semanticCli        *decision.Client
	semanticSovereign  bool
	semanticRules      map[string]string
	semanticCritical   map[string]bool
	semanticFailClosed bool
	triageCli          *decision.Client
	triageSovereign    bool
}

// SetSemanticPolicy attaches an optional additive Google Gemini Decision 2
// policy overlay. Static PolicyConfig.Evaluate ALWAYS runs first; the semantic
// overlay may ONLY escalate DecisionAllow -> DecisionAsk (and raise RiskClass),
// never downgrade deterministic deny or ask decisions.
func (g *PolicyGate) SetSemanticPolicy(cli *decision.Client, sovereign bool, rules map[string]string, criticalRules map[string]bool, failClosedToAsk bool) {
	if g == nil {
		return
	}
	g.semanticCli = cli
	g.semanticSovereign = sovereign
	g.semanticRules = rules
	g.semanticCritical = criticalRules
	g.semanticFailClosed = failClosedToAsk
}

// SetApprovalTriage attaches optional Decision 2 approval risk triage to enrich
// pending approvals and raise RiskClass on security_critical/destructive_data.
func (g *PolicyGate) SetApprovalTriage(cli *decision.Client, sovereign bool) {
	if g == nil {
		return
	}
	g.triageCli = cli
	g.triageSovereign = sovereign
}

// ApprovalIDHeader names the approval that lets a repeated tool call run.
const ApprovalIDHeader = "X-Aegis-Approval-Id"

// actionMCPTool marks approvals only the gate may create.
const actionMCPTool = "mcp.tool"

// approvalConsumer is implemented by stores that can use an approval up.
type approvalConsumer interface {
	Consume(ctx context.Context, id string) error
}

// NewPolicyGate builds the gate. cfg nil asks for every tool. An ask with no
// store refuses loudly (503) rather than running the tool unasked.
func NewPolicyGate(cfg *approval.PolicyConfig, store ApprovalStore, ledger audit.Ledger, notifier approval.Notifier) *PolicyGate {
	return &PolicyGate{cfg: cfg, store: store, ledger: ledger, notifier: notifier, now: time.Now}
}

// Wrap resolves one MCP tool invocation by the verified principal p.
// approvalID is the caller's ApprovalIDHeader, or "". allowed=false carries the
// HTTP status and body that RegisterMCPToolRoutesWithPolicy returns.
func (g *PolicyGate) Wrap(ctx context.Context, p auth.Principal, tool string, args json.RawMessage, approvalID string) (bool, int, any) {
	var semanticViolations []decision.PolicyRuleResult
	semanticCriticalHit := false
	switch g.cfg.Evaluate(tool, string(args)) {
	case approval.DecisionAllow:
		if g.semanticCli != nil && g.semanticCli.Enabled() && len(g.semanticRules) > 0 && !g.semanticSovereign {
			payload := fmt.Sprintf("principal=%s tool=%s args=%s", p.ID, tool, string(args))
			results, err := g.semanticCli.EvaluatePolicies(ctx, g.semanticSovereign, payload, g.semanticRules, 0.50)
			if err != nil {
				if !g.semanticFailClosed {
					return true, 0, nil
				}
				// Fail-closed escalation: require human approval when semantic policy fails.
			} else {
				for _, r := range results {
					if r.Violated && r.Confidence >= 0.85 {
						semanticViolations = append(semanticViolations, r)
						if g.semanticCritical[r.RuleID] {
							semanticCriticalHit = true
						}
					}
				}
				if len(semanticViolations) == 0 {
					return true, 0, nil
				}
			}
		} else {
			return true, 0, nil
		}
	case approval.DecisionDeny:
		return false, 403, map[string]any{"error": "policy_deny", "tool": tool}
	}
	// DecisionAsk - the fail-closed default for unmatched tools or semantic escalations.
	if approvalID != "" {
		return g.redeem(ctx, p, tool, args, approvalID)
	}
	a, err := g.createApproval(ctx, p, tool, args, semanticViolations, semanticCriticalHit)
	if err != nil {
		// Fail closed: the policy says a human must decide and we cannot
		// even record the request. Refusing loudly beats running unasked.
		return false, 503, map[string]any{"error": "policy_ask_unavailable", "tool": tool, "detail": err.Error()}
	}
	return false, 202, pendingBody(a, tool)
}

func pendingBody(a capability.Approval, tool string) map[string]any {
	return map[string]any{"approval_id": a.ID, "state": string(a.State), "tool": tool, "retry_header": ApprovalIDHeader}
}

// redeem lets the call run if approvalID is an approved, unused approval for
// exactly this caller, tool and arguments, and uses it up.
func (g *PolicyGate) redeem(ctx context.Context, p auth.Principal, tool string, args json.RawMessage, approvalID string) (bool, int, any) {
	unavailable := func(err error) (bool, int, any) {
		return false, 503, map[string]any{"error": "policy_ask_unavailable", "tool": tool, "detail": err.Error()}
	}
	consumer, ok := g.store.(approvalConsumer)
	if !ok {
		return unavailable(errors.New("the approval store cannot use approvals up"))
	}
	a, err := g.store.Get(ctx, approvalID)
	if err != nil && !errors.Is(err, approval.ErrApprovalNotFound) {
		return unavailable(err)
	}
	if err != nil || a.Action != actionMCPTool || p.ID == "" || a.PrincipalID != p.ID ||
		a.Payload["tool"] != tool || a.Payload["args"] != string(args) {
		return false, 409, map[string]any{"error": "approval_does_not_match", "tool": tool}
	}
	a.MarkExpiredIfDue()
	if a.State == capability.ApprovalPending {
		return false, 202, pendingBody(a, tool)
	}
	if a.State != capability.ApprovalApproved {
		return false, 409, map[string]any{"error": "approval_not_usable", "state": string(a.State), "tool": tool}
	}
	switch err := consumer.Consume(ctx, a.ID); {
	case errors.Is(err, approval.ErrApprovalConflict): // used before, or expired
		return false, 409, map[string]any{"error": "approval_not_usable", "state": "used_or_expired", "tool": tool}
	case err != nil:
		return unavailable(err)
	}
	if g.ledger != nil {
		if _, err := g.ledger.Append(ctx, auditEventFor(a, "approval.use", p.ID)); err != nil {
			return unavailable(err)
		}
	}
	return true, 0, nil
}

// createApproval records the pending human decision through the F5 broker.
func (g *PolicyGate) createApproval(ctx context.Context, p auth.Principal, tool string, args json.RawMessage, semanticViolations []decision.PolicyRuleResult, semanticCriticalHit bool) (capability.Approval, error) {
	var parsed struct {
		WorkspaceID string               `json:"workspace_id"`
		RiskClass   capability.RiskClass `json:"risk_class"`
	}
	_ = json.Unmarshal(args, &parsed)

	// The caller may raise the risk it states, never lower it.
	risk := capability.RiskWriteShared
	if parsed.RiskClass.Valid() && RiskRank(parsed.RiskClass) > RiskRank(risk) {
		risk = parsed.RiskClass
	}
	if semanticCriticalHit && RiskRank(capability.RiskDestructive) > RiskRank(risk) {
		risk = capability.RiskDestructive
	}
	payloadMap := map[string]any{"tool": tool, "args": string(args)}
	if len(semanticViolations) > 0 {
		payloadMap["semantic_policy_violations"] = semanticViolations
	}
	if g.triageCli != nil && g.triageCli.Enabled() && !g.triageSovereign {
		tr := g.triageCli.TriageApprovalRisk(ctx, g.triageSovereign, actionMCPTool, tool, string(args))
		if tr.Source != "fallback" {
			payloadMap["semantic_triage"] = tr
			if (tr.Priority == "security_critical" || tr.Priority == "destructive_data") && tr.Confidence >= 0.85 {
				if RiskRank(capability.RiskDestructive) > RiskRank(risk) {
					risk = capability.RiskDestructive
				}
			}
		}
	}
	ws := parsed.WorkspaceID // already checked against p by sanitizeMCPArgs
	if ws == "" && len(p.Workspaces) > 0 {
		ws = p.Workspaces[0]
	}
	if ws == "" {
		ws = defaultWorkspaceID
	}
	principal := p.ID
	if principal == "" {
		principal = "mcp_unattributed"
	}

	now := g.now()
	a := capability.Approval{
		// newULID keeps approval ids in the same scheme as run_/tsk_/evt_ and
		// avoids the Nanosecond-clock collision window of apr_<unixnano>.
		ID:          "apr_" + newULID(),
		TaskID:      "mcp:" + tool,
		RunID:       p.RunID,
		PrincipalID: principal,
		AuthorityChain: authorityChain(ctx, principal, ws),
		WorkspaceID: ws,
		Action:      actionMCPTool,
		RiskClass:   risk,
		Payload:     payloadMap,
		State:       capability.ApprovalPending,
		CreatedAt:   now,
		ExpiresAt:   now.Add(time.Hour),
	}
	if g.store == nil {
		return capability.Approval{}, fmt.Errorf("no approval store configured for the policy gate")
	}
	if err := g.store.Create(ctx, a); err != nil {
		return capability.Approval{}, fmt.Errorf("store approval: %w", err)
	}
	if ApprovalCardHook != nil {
		ApprovalCardHook(ctx, a, "open")
	}
	if g.ledger != nil {
		_, _ = g.ledger.Append(ctx, auditEventFor(a, "approval.create", a.PrincipalID))
	}
	if g.notifier != nil {
		if b, err := json.Marshal(a); err == nil {
			// Best-effort: notification failure must not fail the gate - the
			// escalation worker is the guaranteed channel (sec 9 escalation).
			_ = g.notifier.Send(ctx, a.WorkspaceID, "approval.create", b)
		}
	}
	return a, nil
}
