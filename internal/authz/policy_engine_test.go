package authz

import (
	"errors"
	"testing"

	"github.com/aegis/aegis/internal/auth"
)

func TestPolicyEngineDenyOverridesAndListCarving(t *testing.T) {
	eng := NewNativePolicyEngine(DenyModeEnforce)
	// Wildcard allow on all factories + explicit deny on fac_secret.
	eng.AddRule(ScopeRule{Subject: "usr_alice", WorkspaceID: "ws_1", ResourceType: "factory", ResourceID: "*", Action: "read", Effect: EffectAllow})
	eng.AddRule(ScopeRule{Subject: "usr_alice", WorkspaceID: "ws_1", ResourceType: "factory", ResourceID: "fac_secret", Action: "read", Effect: EffectDeny})

	alice := auth.Principal{ID: "usr_alice", Kind: auth.KindHuman, Workspaces: []string{"ws_1"}}
	bob := auth.Principal{ID: "usr_bob", Kind: auth.KindHuman, Workspaces: []string{"ws_1"}}

	// Deny wins over wildcard allow for alice.
	dSecret := eng.CheckResource(alice, "ws_1", "factory", "fac_secret", "read")
	if dSecret.Allowed || !dSecret.Denied || dSecret.Reason != "explicit_deny" {
		t.Fatalf("expected explicit_deny on fac_secret, got %+v", dSecret)
	}
	dPublic := eng.CheckResource(alice, "ws_1", "factory", "fac_public", "read")
	if !dPublic.Allowed || dPublic.Denied {
		t.Fatalf("expected allow on fac_public, got %+v", dPublic)
	}

	// List carving removes fac_secret for alice while leaving it visible for bob.
	type fac struct{ ID string }
	all := []fac{{ID: "fac_public"}, {ID: "fac_secret"}, {ID: "fac_docs"}}

	deniedAlice := eng.DeniedResourceIDs(alice, "ws_1", "factory", "read")
	visibleAlice := FilterDenied(all, func(f fac) string { return f.ID }, deniedAlice)
	if len(visibleAlice) != 2 || visibleAlice[0].ID != "fac_public" || visibleAlice[1].ID != "fac_docs" {
		t.Fatalf("fac_secret leaked into alice list: %+v", visibleAlice)
	}

	deniedBob := eng.DeniedResourceIDs(bob, "ws_1", "factory", "read")
	visibleBob := FilterDenied(all, func(f fac) string { return f.ID }, deniedBob)
	if len(visibleBob) != 3 {
		t.Fatalf("bob should see all 3 factories, got %+v", visibleBob)
	}

	// Observe mode logs and does not block or carve during rollout.
	eng.SetMode(DenyModeObserve)
	dObs := eng.CheckResource(alice, "ws_1", "factory", "fac_secret", "read")
	if !dObs.Allowed || !dObs.Observed || !dObs.Denied {
		t.Fatalf("observe mode should allow with Observed=true, got %+v", dObs)
	}
	if len(eng.DeniedResourceIDs(alice, "ws_1", "factory", "read")) != 0 {
		t.Fatalf("observe mode must not carve list items")
	}
}

func TestCheckCanRemoveAdminBlocksLastAdmin(t *testing.T) {
	if err := CheckCanRemoveAdmin([]string{"usr_admin1"}, "usr_admin1"); !errors.Is(err, ErrLastAdminLockout) {
		t.Fatalf("removing last admin must fail with ErrLastAdminLockout, got %v", err)
	}
	// Duplicate IDs of the same single admin must still fail.
	if err := CheckCanRemoveAdmin([]string{"usr_admin1", "usr_admin1"}, "usr_admin1"); !errors.Is(err, ErrLastAdminLockout) {
		t.Fatalf("duplicate single admin must fail with ErrLastAdminLockout, got %v", err)
	}
	// Removing one of two admins succeeds.
	if err := CheckCanRemoveAdmin([]string{"usr_admin1", "usr_admin2"}, "usr_admin1"); err != nil {
		t.Fatalf("removing one of two admins failed: %v", err)
	}
	// Removing a non-admin succeeds.
	if err := CheckCanRemoveAdmin([]string{"usr_admin1"}, "usr_member"); err != nil {
		t.Fatalf("removing non-admin failed: %v", err)
	}
}
