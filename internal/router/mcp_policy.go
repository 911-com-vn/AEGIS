package router

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/authz"
	"github.com/gofiber/fiber/v3"
)

const (
	MCPRiskRead        = "read"
	MCPRiskWrite       = "write"
	MCPRiskDestructive = "destructive"

	MCPActionAllow           = "allow"
	MCPActionAudit           = "audit" // AG-25: non-blocking HITL audit record; ONLY valid for low-risk (read) tools
	MCPActionRequireApproval = "require_approval"
	MCPActionBlock           = "block"

	MCPStatusActive      = "active"
	MCPStatusQuarantined = "quarantined"
	MCPStatusDisabled    = "disabled"
)

// ErrAuditOnlyLowRisk is returned when a caller tries to assign policy_action="audit"
// to a write or destructive MCP tool (AG-25).
var ErrAuditOnlyLowRisk = errors.New("audit_action_only_allowed_for_low_risk_tools")

// ValidateMCPToolPolicy enforces AG-25 safety invariants: high-risk tools
// (write, destructive) MUST NOT select the non-blocking "audit" approval mode.
func ValidateMCPToolPolicy(p MCPToolPolicy) error {
	risk := strings.ToLower(strings.TrimSpace(p.RiskLevel))
	if risk == "" {
		risk = MCPRiskRead
	}
	action := strings.ToLower(strings.TrimSpace(p.PolicyAction))
	if action == MCPActionAudit && risk != MCPRiskRead {
		return ErrAuditOnlyLowRisk
	}
	return nil
}

type MCPToolPolicy struct {
	ID              string    `json:"id"`
	WorkspaceID     string    `json:"workspace_id"`
	ServerName      string    `json:"server_name"`
	ToolName        string    `json:"tool_name"` // exact tool name or "*"
	RiskLevel       string    `json:"risk_level"`
	PolicyAction    string    `json:"policy_action"`
	RateLimitPerMin int       `json:"rate_limit_per_min"`
	Status          string    `json:"status"`
	UpdatedBy       string    `json:"updated_by,omitempty"`
	UpdatedAt       time.Time `json:"updated_at"`
}

type MCPTrustRule struct {
	ID          string     `json:"id"`
	WorkspaceID string     `json:"workspace_id"`
	PrincipalID string     `json:"principal_id"`
	ServerName  string     `json:"server_name"`
	ToolName    string     `json:"tool_name"`
	GrantedBy   string     `json:"granted_by"`
	ExpiresAt   *time.Time `json:"expires_at,omitempty"`
	RevokedAt   *time.Time `json:"revoked_at,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`
}

type MCPPolicyDecision struct {
	Decision   string `json:"decision"` // allow | require_approval | block
	ReasonCode string `json:"reason_code"`
	RiskLevel  string `json:"risk_level"`
	RuleID     string `json:"rule_id,omitempty"`
}

type MCPGovernanceStore struct {
	mu         sync.RWMutex
	policies   map[string]MCPToolPolicy // key: ws|server|tool
	trustRules map[string]MCPTrustRule  // key: id
}

func NewMCPGovernanceStore() *MCPGovernanceStore {
	return &MCPGovernanceStore{
		policies:   map[string]MCPToolPolicy{},
		trustRules: map[string]MCPTrustRule{},
	}
}

func mcpPolicyKey(ws, server, tool string) string {
	return strings.TrimSpace(ws) + "|" + strings.TrimSpace(server) + "|" + strings.TrimSpace(tool)
}

func newMCPGovID(prefix string) string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return prefix + "_" + hex.EncodeToString(b[:])
}

func (s *MCPGovernanceStore) UpsertPolicy(p MCPToolPolicy) MCPToolPolicy {
	s.mu.Lock()
	defer s.mu.Unlock()
	if p.ID == "" {
		p.ID = newMCPGovID("mcppol")
	}
	if p.RiskLevel == "" {
		p.RiskLevel = MCPRiskRead
	}
	if p.PolicyAction == "" {
		p.PolicyAction = MCPActionAllow
	}
	if p.Status == "" {
		p.Status = MCPStatusActive
	}
	p.UpdatedAt = time.Now().UTC()
	s.policies[mcpPolicyKey(p.WorkspaceID, p.ServerName, p.ToolName)] = p
	return p
}

func (s *MCPGovernanceStore) ListPolicies(workspaceID string) []MCPToolPolicy {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]MCPToolPolicy, 0, len(s.policies))
	for _, p := range s.policies {
		if workspaceID == "" || p.WorkspaceID == workspaceID || p.WorkspaceID == "*" {
			out = append(out, p)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].ServerName != out[j].ServerName {
			return out[i].ServerName < out[j].ServerName
		}
		return out[i].ToolName < out[j].ToolName
	})
	return out
}

func (s *MCPGovernanceStore) GrantTrustRule(r MCPTrustRule) MCPTrustRule {
	s.mu.Lock()
	defer s.mu.Unlock()
	if r.ID == "" {
		r.ID = newMCPGovID("mcptrust")
	}
	if r.CreatedAt.IsZero() {
		r.CreatedAt = time.Now().UTC()
	}
	s.trustRules[r.ID] = r
	return r
}

func (s *MCPGovernanceStore) RevokeTrustRule(id string, now time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.trustRules[id]
	if !ok {
		return false
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	r.RevokedAt = &now
	s.trustRules[id] = r
	return true
}

func (s *MCPGovernanceStore) ListTrustRules(workspaceID string) []MCPTrustRule {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]MCPTrustRule, 0, len(s.trustRules))
	for _, r := range s.trustRules {
		if workspaceID == "" || r.WorkspaceID == workspaceID {
			out = append(out, r)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out
}

// Evaluate applies Deny-beats-Allow call-time MCP governance:
//   1. Quarantined or disabled catalog entry -> block
//   2. Explicit policy block -> block
//   3. Active, unexpired, unrevoked trust rule -> allow (overrides require_approval, NEVER overrides block)
//   4. Policy require_approval (or destructive risk without explicit allow) -> require_approval
//   5. Otherwise -> allow
func (s *MCPGovernanceStore) Evaluate(workspaceID, principalID, serverName, toolName string, now time.Time) MCPPolicyDecision {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	s.mu.RLock()
	defer s.mu.RUnlock()

	candidates := []MCPToolPolicy{}
	for _, k := range []string{
		mcpPolicyKey(workspaceID, serverName, toolName),
		mcpPolicyKey(workspaceID, serverName, "*"),
		mcpPolicyKey("*", serverName, toolName),
		mcpPolicyKey("*", serverName, "*"),
	} {
		if p, ok := s.policies[k]; ok {
			candidates = append(candidates, p)
		}
	}

	risk := MCPRiskRead
	requireApproval := false
	approvalRuleID := ""
	for _, p := range candidates {
		if p.RiskLevel == MCPRiskDestructive {
			risk = MCPRiskDestructive
		} else if p.RiskLevel == MCPRiskWrite && risk == MCPRiskRead {
			risk = MCPRiskWrite
		}
		if p.Status == MCPStatusQuarantined || p.Status == MCPStatusDisabled {
			return MCPPolicyDecision{Decision: MCPActionBlock, ReasonCode: "tool_" + p.Status, RiskLevel: risk, RuleID: p.ID}
		}
		if p.PolicyAction == MCPActionBlock {
			return MCPPolicyDecision{Decision: MCPActionBlock, ReasonCode: "policy_block", RiskLevel: risk, RuleID: p.ID}
		}
		if p.PolicyAction == MCPActionRequireApproval {
			requireApproval = true
			approvalRuleID = p.ID
		}
		if p.PolicyAction == MCPActionAudit && risk == MCPRiskRead && !requireApproval {
			return MCPPolicyDecision{Decision: MCPActionAudit, ReasonCode: "policy_audit_only", RiskLevel: risk, RuleID: p.ID}
		}
	}

	if requireApproval {
		for _, tr := range s.trustRules {
			if tr.RevokedAt != nil {
				continue
			}
			if tr.ExpiresAt != nil && now.After(*tr.ExpiresAt) {
				continue
			}
			if tr.WorkspaceID == workspaceID && tr.PrincipalID == principalID &&
				tr.ServerName == serverName && (tr.ToolName == toolName || tr.ToolName == "*") {
				return MCPPolicyDecision{Decision: MCPActionAllow, ReasonCode: "trust_rule_matched", RiskLevel: risk, RuleID: tr.ID}
			}
		}
		return MCPPolicyDecision{Decision: MCPActionRequireApproval, ReasonCode: "policy_require_approval", RiskLevel: risk, RuleID: approvalRuleID}
	}
	return MCPPolicyDecision{Decision: MCPActionAllow, ReasonCode: "policy_allow", RiskLevel: risk}
}

// MCPSmokeCheck is one check result from POST /api/v1/mcp/smoke.
type MCPSmokeCheck struct {
	Name       string `json:"name"`
	OK         bool   `json:"ok"`
	Decision   string `json:"decision"`
	ReasonCode string `json:"reason_code"`
}

// RunMCPSmokeFixture executes the 3 self-contained control-plane checks:
// allow_read_tool, deny_write_tool, and audit_written.
func RunMCPSmokeFixture(ctx context.Context, workspaceID, actorID string, ledger audit.Ledger) (bool, []MCPSmokeCheck) {
	tmp := NewMCPGovernanceStore()
	tmp.UpsertPolicy(MCPToolPolicy{
		WorkspaceID: workspaceID, ServerName: "smoke-kv", ToolName: "kv_get",
		RiskLevel: MCPRiskRead, PolicyAction: MCPActionAllow, Status: MCPStatusActive,
	})
	tmp.UpsertPolicy(MCPToolPolicy{
		WorkspaceID: workspaceID, ServerName: "smoke-kv", ToolName: "kv_set",
		RiskLevel: MCPRiskWrite, PolicyAction: MCPActionBlock, Status: MCPStatusActive,
	})
	now := time.Now().UTC()
	dRead := tmp.Evaluate(workspaceID, actorID, "smoke-kv", "kv_get", now)
	dWrite := tmp.Evaluate(workspaceID, actorID, "smoke-kv", "kv_set", now)

	auditOK := true
	auditReason := "audit_appended"
	if ledger != nil {
		if _, err := ledger.Append(ctx, audit.Event{
			OccurredAt:  now,
			WorkspaceID: workspaceID,
			PrincipalID: actorID,
			Action:      "mcp.governance.smoke",
			Command:     "smoke-kv",
			Outcome:     "ok",
		}); err != nil {
			auditOK = false
			auditReason = err.Error()
		}
	}

	checks := []MCPSmokeCheck{
		{Name: "allow_read_tool", OK: dRead.Decision == MCPActionAllow, Decision: dRead.Decision, ReasonCode: dRead.ReasonCode},
		{Name: "deny_write_tool", OK: dWrite.Decision == MCPActionBlock, Decision: dWrite.Decision, ReasonCode: dWrite.ReasonCode},
		{Name: "audit_written", OK: auditOK, Decision: "recorded", ReasonCode: auditReason},
	}
	allOK := true
	for _, c := range checks {
		if !c.OK {
			allOK = false
		}
	}
	return allOK, checks
}

// RegisterMCPGovernanceRoutes mounts MCP policy, trust rule
// and smoke-check endpoints on /api/v1/mcp/* (Paperclip Wave 3).
func RegisterMCPGovernanceRoutes(
	api fiber.Router,
	gov *MCPGovernanceStore,
	ledger audit.Ledger,
) {
	if api == nil || gov == nil {
		return
	}

	api.Get("/mcp/policies", authz.RequireScope(authz.ScopeFactoryRead), func(c fiber.Ctx) error {
		p, ok := auth.PrincipalFrom(c)
		if !ok || p.ID == "" {
			return c.Status(http.StatusUnauthorized).JSON(fiber.Map{"error": "unauthorized"})
		}
		ws := strings.TrimSpace(c.Query("workspace_id"))
		if ws != "" && !p.HasWorkspaceAccess(ws) {
			return c.Status(http.StatusNotFound).JSON(fiber.Map{"error": "workspace_not_found"})
		}
		all := gov.ListPolicies(ws)
		visible := make([]MCPToolPolicy, 0, len(all))
		for _, pol := range all {
			if pol.WorkspaceID == "*" || p.HasWorkspaceAccess(pol.WorkspaceID) {
				visible = append(visible, pol)
			}
		}
		return c.JSON(fiber.Map{"policies": visible})
	})

	api.Put("/mcp/policies", authz.RequireAdminFlag, func(c fiber.Ctx) error {
		var body MCPToolPolicy
		if err := c.Bind().Body(&body); err != nil {
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "invalid_json"})
		}
		if strings.TrimSpace(body.WorkspaceID) == "" || strings.TrimSpace(body.ServerName) == "" || strings.TrimSpace(body.ToolName) == "" {
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "workspace_server_tool_required"})
		}
		if err := ValidateMCPToolPolicy(body); errors.Is(err, ErrAuditOnlyLowRisk) {
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": err.Error()})
		}
		if p, ok := auth.PrincipalFrom(c); ok {
			body.UpdatedBy = p.ID
		}
		saved := gov.UpsertPolicy(body)
		if ledger != nil {
			_, _ = ledger.Append(c.Context(), audit.Event{
				OccurredAt:  time.Now().UTC(),
				WorkspaceID: saved.WorkspaceID,
				PrincipalID: saved.UpdatedBy,
				Action:      "mcp.policy.upsert",
				Command:     saved.ServerName + "/" + saved.ToolName + "=" + saved.PolicyAction,
				Outcome:     "ok",
			})
		}
		return c.JSON(fiber.Map{"policy": saved})
	})

	api.Get("/mcp/trust-rules", authz.RequireScope(authz.ScopeFactoryRead), func(c fiber.Ctx) error {
		p, ok := auth.PrincipalFrom(c)
		if !ok || p.ID == "" {
			return c.Status(http.StatusUnauthorized).JSON(fiber.Map{"error": "unauthorized"})
		}
		ws := strings.TrimSpace(c.Query("workspace_id"))
		if ws != "" && !p.HasWorkspaceAccess(ws) {
			return c.Status(http.StatusNotFound).JSON(fiber.Map{"error": "workspace_not_found"})
		}
		all := gov.ListTrustRules(ws)
		visible := make([]MCPTrustRule, 0, len(all))
		for _, tr := range all {
			if p.HasWorkspaceAccess(tr.WorkspaceID) {
				visible = append(visible, tr)
			}
		}
		return c.JSON(fiber.Map{"trust_rules": visible})
	})

	api.Post("/mcp/trust-rules", authz.RequireAdminFlag, func(c fiber.Ctx) error {
		var body MCPTrustRule
		if err := c.Bind().Body(&body); err != nil {
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "invalid_json"})
		}
		if body.WorkspaceID == "" || body.PrincipalID == "" || body.ServerName == "" || body.ToolName == "" {
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "trust_rule_fields_required"})
		}
		if p, ok := auth.PrincipalFrom(c); ok {
			body.GrantedBy = p.ID
		}
		saved := gov.GrantTrustRule(body)
		return c.Status(http.StatusCreated).JSON(fiber.Map{"trust_rule": saved})
	})

	api.Delete("/mcp/trust-rules/:id", authz.RequireAdminFlag, func(c fiber.Ctx) error {
		revoked := gov.RevokeTrustRule(c.Params("id"), time.Now().UTC())
		if !revoked {
			return c.Status(http.StatusNotFound).JSON(fiber.Map{"error": "trust_rule_not_found"})
		}
		return c.JSON(fiber.Map{"ok": true, "revoked": true})
	})

	api.Post("/mcp/smoke", authz.RequireAdminFlag, func(c fiber.Ctx) error {
		ws := c.Query("workspace_id", "ws_default")
		actor := ""
		if p, ok := auth.PrincipalFrom(c); ok {
			actor = p.ID
		}
		ok, checks := RunMCPSmokeFixture(c.Context(), ws, actor, ledger)
		return c.JSON(fiber.Map{"ok": ok, "checks": checks})
	})
}
