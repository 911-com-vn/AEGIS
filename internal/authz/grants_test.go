package authz

import "testing"

func TestEvaluateEffectivePermission_IntersectionAndScope(t *testing.T) {
	yes := true
	no := false

	// Scoped grant matches factory -> allowed.
	dec := EvaluateEffectivePermission(PermissionEvalInput{
		PrincipalKind:   "agent",
		WorkspaceRole:   "operator",
		TrustTier:       "standard",
		PermissionKey:   "factories:write",
		TargetFactoryID: "fac_1",
		Grants: []ScopedGrant{
			{PermissionKey: "factories:write", Scope: map[string]any{"factory_ids": []string{"fac_1"}}},
		},
		ResponsibleHumanAllowed: &yes,
	})
	if !dec.Allowed {
		t.Fatalf("expected allowed for matching factory scope, got %+v", dec)
	}

	// Wrong factory -> denied.
	dec2 := EvaluateEffectivePermission(PermissionEvalInput{
		PrincipalKind:   "agent",
		WorkspaceRole:   "operator",
		TrustTier:       "standard",
		PermissionKey:   "factories:write",
		TargetFactoryID: "fac_2",
		Grants: []ScopedGrant{
			{PermissionKey: "factories:write", Scope: map[string]any{"factory_ids": []string{"fac_1"}}},
		},
		ResponsibleHumanAllowed: &yes,
	})
	if dec2.Allowed || dec2.Reason != "grant_scope_mismatch" {
		t.Fatalf("expected grant_scope_mismatch, got %+v", dec2)
	}

	// Responsible human denied -> agent denied even with grant.
	dec3 := EvaluateEffectivePermission(PermissionEvalInput{
		PrincipalKind:           "agent",
		WorkspaceRole:           "admin",
		TrustTier:               "standard",
		PermissionKey:           "factories:write",
		ResponsibleHumanAllowed: &no,
	})
	if dec3.Allowed || dec3.Reason != "responsible_human_denied" {
		t.Fatalf("expected responsible_human_denied, got %+v", dec3)
	}

	// Low trust blocks high privilege even for admin role.
	dec4 := EvaluateEffectivePermission(PermissionEvalInput{
		PrincipalKind: "agent",
		WorkspaceRole: "admin",
		TrustTier:     "low",
		PermissionKey: "permissions:manage",
	})
	if dec4.Allowed || dec4.Reason != "low_trust_blocks_high_privilege" {
		t.Fatalf("expected low_trust_blocks_high_privilege, got %+v", dec4)
	}
}

func TestCheckAgentInteraction_Bidirectional(t *testing.T) {
	// Default unrestricted -> allowed.
	if ok, _ := CheckAgentInteraction(nil, nil, OpAssignAgent); !ok {
		t.Fatalf("expected default assign allowed")
	}

	// Target blocks incoming assignments -> denied even when sender allows.
	if ok, reason := CheckAgentInteraction(
		map[string]bool{"canAssignTasksToAgents": true},
		map[string]bool{"canReceiveAssignmentsFromAgents": false},
		OpAssignAgent,
	); ok || reason != "target_blocked:canReceiveAssignmentsFromAgents" {
		t.Fatalf("expected target_blocked, got ok=%v reason=%s", ok, reason)
	}

	// Sender blocks outgoing config changes -> denied.
	if ok, reason := CheckAgentInteraction(
		map[string]bool{"canConfigureOtherAgents": false},
		nil,
		OpConfigureAgent,
	); ok || reason != "sender_blocked:canConfigureOtherAgents" {
		t.Fatalf("expected sender_blocked, got ok=%v reason=%s", ok, reason)
	}
}
