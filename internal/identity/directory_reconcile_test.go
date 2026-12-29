package identity

import "testing"

func TestPlanDirectorySyncPurePlanner(t *testing.T) {
	// Blocking case: duplicate provider user ID.
	blocked := PlanDirectorySync(
		[]DirectoryEntry{{ProviderUserID: "u1", Email: "a@x.com"}, {ProviderUserID: "u1", Email: "b@x.com"}},
		nil, nil,
	)
	if len(blocked.Blocked) == 0 || blocked.Blocked[0] != BlockDuplicateProviderUserID {
		t.Fatalf("expected duplicate_provider_user_id block, got %+v", blocked)
	}

	// Happy path: create, update, skip, remove.
	plan := PlanDirectorySync(
		[]DirectoryEntry{
			{ProviderUserID: "u1", DisplayName: "Alice New", Email: "alice@x.com"},
			{ProviderUserID: "u2", DisplayName: "Bob", Email: "BOB@x.com"},
			{ProviderUserID: "u3", DisplayName: "NoMail", Email: ""},
		},
		[]CurrentIdentity{
			{IdentityID: "id1", ProviderUserID: "u1", DisplayName: "Alice Old", Email: "alice@x.com"},
			{IdentityID: "id9", ProviderUserID: "u9", DisplayName: "Gone", Email: "gone@x.com"},
		},
		[]ContactRecord{{ContactID: "c2", Email: "bob@x.com"}},
	)
	if len(plan.Blocked) != 0 {
		t.Fatalf("unexpected blocks: %+v", plan.Blocked)
	}
	ops := map[string]string{}
	for _, a := range plan.Actions {
		ops[a.ProviderUserID] = a.Op
	}
	if ops["u1"] != "update" || ops["u2"] != "create" || ops["u3"] != "skip" || ops["u9"] != "remove" {
		t.Fatalf("unexpected plan ops: %+v", ops)
	}
}
