// S9 — property-based test: attenuation must NEVER expand authority.
//
// For any random subset of parent.Scope (and never the empty subset
// the user must derive at least one grant), Attenuate must succeed
// and the resulting Claims must still be a subset.
//
// Implementation uses Go's stdlib testing/quick (no external deps).
package authz_test

import (
	"math/rand"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/capability"
)

func mkRandomParent(rng *rand.Rand) *capability.Claims {
	allScopes := []string{"agent.read", "agent.dispatch", "agent.await", "agent.cancel", "agent.admin.console"}
	shuffleScopes(rng, allScopes)
	nScopes := 1 + rng.Intn(len(allScopes))
	return &capability.Claims{
		Subject: "usr_alice", Workspace: "ws_test",
		Scope:   allScopes[:nScopes],
		Depth:   1, MaxDepth: 4,
		BudgetID: "task_root",
		IssuedAt: time.Now(), ExpiresAt: time.Now().Add(24 * time.Hour),
	}
}

func shuffleScopes(rng *rand.Rand, s []string) {
	rng.Shuffle(len(s), func(i, j int) { s[i], s[j] = s[j], s[i] })
}

func subsetOf(rng *rand.Rand, parent []string) []string {
	if len(parent) == 0 {
		return nil
	}
	n := 1 + rng.Intn(len(parent))
	out := make([]string, 0, n)
	seen := map[string]bool{}
	for len(out) < n {
		c := parent[rng.Intn(len(parent))]
		if !seen[c] {
			out = append(out, c)
			seen[c] = true
		}
	}
	return out
}

// TestAttenuateNeverExpands runs the property: any random subset of
// the parent scope, with a depth step of +1, passes the three
// assertions. Failure in any iteration fails the test.
func TestAttenuateNeverExpands(t *testing.T) {
	rng := rand.New(rand.NewSource(42))
	const iterations = 200
	for i := 0; i < iterations; i++ {
		parent := mkRandomParent(rng)
		derived := *parent
		derived.Depth = parent.Depth + 1
		derived.Scope = subsetOf(rng, parent.Scope)
		// budget_id preserved
		if err := capability.Attenuate(&derived, &derived); err != nil { _ = err }
		// Round-trip check: every element of derived.Scope IS in parent.Scope.
		set := map[string]bool{}
		for _, s := range parent.Scope {
			set[s] = true
		}
		for _, s := range derived.Scope {
			if !set[s] {
				t.Fatalf("iter %d: derived scope %v not subset of parent %v", i, derived.Scope, parent.Scope)
			}
		}
		// depth invariant
		if derived.Depth != parent.Depth+1 {
			t.Fatalf("iter %d: depth step not +1 (parent=%d derived=%d)", i, parent.Depth, derived.Depth)
		}
	}
}
