package identity

import (
	"slices"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/capability"
)

func TestAuthorityChain(t *testing.T) {
	now := time.Now()
	store := capability.NewMemoryTokenStore()
	add := func(id, ws string, expires time.Time, revoked bool, chain ...string) {
		if err := store.Create(t.Context(), capability.TokenRecord{TokenID: id, SubjectID: "agt_sub", WorkspaceID: ws,
			AuthorityChain: chain, ExpiresAt: expires, Revoked: revoked}); err != nil {
			t.Fatal(err)
		}
	}
	add("cap_1", "ws_a", now.Add(time.Hour), false, "usr_root", "agt_parent", "agt_sub")
	add("cap_2", "ws_a", now.Add(-time.Hour), false, "usr_expired", "agt_sub")
	add("cap_3", "ws_a", now.Add(time.Hour), true, "usr_revoked", "agt_sub")
	add("cap_4", "ws_b", now.Add(time.Hour), false, "usr_other", "agt_sub")

	for _, tc := range []struct {
		id, ws string
		want   []string
	}{
		{"agt_sub", "ws_a", []string{"usr_root", "agt_parent", "agt_sub"}},
		{"agt_sub", "ws_b", []string{"usr_other", "agt_sub"}},
		{"agt_sub", "ws_none", []string{"agt_sub"}},
		{"usr_x", "ws_a", []string{"usr_x"}},
		{"", "ws_a", nil},
	} {
		got, err := AuthorityChain(t.Context(), store, tc.id, tc.ws, now)
		if err != nil || !slices.Equal(got, tc.want) {
			t.Errorf("%s in %s: %v (%v), want %v", tc.id, tc.ws, got, err, tc.want)
		}
	}
}
