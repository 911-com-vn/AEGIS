package router

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/audit"
)

func TestMCPPolicy_DenyBeatsAllowAndTrustRuleOverridesApprovalOnly(t *testing.T) {
	gov := NewMCPGovernanceStore()
	now := time.Now().UTC()

	gov.UpsertPolicy(MCPToolPolicy{
		WorkspaceID: "ws_a", ServerName: "github", ToolName: "create_pr",
		RiskLevel: MCPRiskWrite, PolicyAction: MCPActionRequireApproval, Status: MCPStatusActive,
	})
	gov.UpsertPolicy(MCPToolPolicy{
		WorkspaceID: "ws_a", ServerName: "github", ToolName: "delete_repo",
		RiskLevel: MCPRiskDestructive, PolicyAction: MCPActionBlock, Status: MCPStatusActive,
	})
	gov.UpsertPolicy(MCPToolPolicy{
		WorkspaceID: "ws_a", ServerName: "legacy", ToolName: "*",
		RiskLevel: MCPRiskRead, PolicyAction: MCPActionAllow, Status: MCPStatusQuarantined,
	})

	// Require approval before trust rule.
	if d := gov.Evaluate("ws_a", "agt_1", "github", "create_pr", now); d.Decision != MCPActionRequireApproval {
		t.Fatalf("expected require_approval, got %+v", d)
	}
	// Grant trust rule -> allows create_pr, still cannot override block on delete_repo.
	exp := now.Add(time.Hour)
	tr := gov.GrantTrustRule(MCPTrustRule{
		WorkspaceID: "ws_a", PrincipalID: "agt_1", ServerName: "github", ToolName: "*",
		GrantedBy: "usr_admin", ExpiresAt: &exp,
	})
	if d := gov.Evaluate("ws_a", "agt_1", "github", "create_pr", now); d.Decision != MCPActionAllow || d.ReasonCode != "trust_rule_matched" {
		t.Fatalf("expected trust_rule_matched allow, got %+v", d)
	}
	if d := gov.Evaluate("ws_a", "agt_1", "github", "delete_repo", now); d.Decision != MCPActionBlock {
		t.Fatalf("deny must beat trust rule, got %+v", d)
	}
	// Revoking trust rule immediately restores require_approval.
	if !gov.RevokeTrustRule(tr.ID, now) {
		t.Fatalf("expected revoke to succeed")
	}
	if d := gov.Evaluate("ws_a", "agt_1", "github", "create_pr", now); d.Decision != MCPActionRequireApproval {
		t.Fatalf("expected require_approval after revoke, got %+v", d)
	}
	// Quarantined server always blocks.
	if d := gov.Evaluate("ws_a", "agt_1", "legacy", "list", now); d.Decision != MCPActionBlock || d.ReasonCode != "tool_quarantined" {
		t.Fatalf("expected tool_quarantined block, got %+v", d)
	}
}

func TestMCPPayloadPaging_Claude24KCapAndCrossRunIsolation(t *testing.T) {
	store := NewMCPPayloadStore()
	big := []byte(strings.Repeat("0123456789", 3000)) // 30,000 bytes > 24,000 Claude cap

	first := store.StoreAndPage("claude", "ws_a", "run_1", big)
	if !first.Truncated || first.AssetID == "" || first.NextOffset != MCPClaudeMaxPayloadBytes || first.EOF {
		t.Fatalf("unexpected first page: %+v", first)
	}

	// Cross-run read must be denied.
	if _, err := store.ReadPage(first.AssetID, "ws_a", "run_other", "claude", first.NextOffset, 0); !errors.Is(err, ErrMCPAssetDenied) {
		t.Fatalf("expected cross-run access denied, got %v", err)
	}

	// Same-run second page completes exact payload reconstruction.
	second, err := store.ReadPage(first.AssetID, "ws_a", "run_1", "claude", first.NextOffset, 0)
	if err != nil {
		t.Fatalf("ReadPage failed: %v", err)
	}
	if !second.EOF || first.Data+second.Data != string(big) {
		t.Fatalf("reconstructed payload mismatch: len=%d want=%d eof=%v", len(first.Data)+len(second.Data), len(big), second.EOF)
	}
}

func TestMCPSmoke_AllThreeChecksPass(t *testing.T) {
	ok, checks := RunMCPSmokeFixture(context.Background(), "ws_default", "usr_admin", audit.NoopLedger{})
	if !ok || len(checks) != 3 {
		t.Fatalf("expected smoke ok with 3 checks, got ok=%v checks=%+v", ok, checks)
	}
}
