// tests for the P0-C3 fix — verifies the typed authorization
// helper rejects each of the four scenarios in the spec.
package router

import (
	"errors"
	"testing"

	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/capability"
)

func approvalFor(p auth.Principal) capability.Approval {
	return capability.Approval{
		ID:          "apr_1",
		PrincipalID: p.ID,
		WorkspaceID: "ws_x",
		RiskClass:   capability.RiskRead,
	}
}

func TestAuthorizeDecisionNoPrincipal(t *testing.T) {
	a := approvalFor(auth.Principal{ID: "usr_alice"})
	err := AuthorizeDecision(auth.Principal{}, a)
	if err == nil {
		t.Fatal("expected error for zero principal")
	}
	de, ok := err.(*DecisionAuthError)
	if !ok {
		t.Fatalf("expected *DecisionAuthError, got %T", err)
	}
	if de.StatusCode != 401 || de.Code != CodeNoPrincipal {
		t.Errorf("got %d/%s want 401/%s", de.StatusCode, de.Code, CodeNoPrincipal)
	}
}

func TestAuthorizeDecisionAgentRejected(t *testing.T) {
	a := approvalFor(auth.Principal{ID: "usr_alice"})
	agent := auth.Principal{ID: "agt_007", Kind: auth.KindAgent, Workspaces: []string{"ws_x"}}
	err := AuthorizeDecision(agent, a)
	if err == nil {
		t.Fatal("expected error for agent decider (S7)")
	}
	de := err.(*DecisionAuthError)
	if de.StatusCode != 403 || de.Code != CodeAgentDecider {
		t.Errorf("got %d/%s want 403/%s", de.StatusCode, de.Code, CodeAgentDecider)
	}
}

func TestAuthorizeDecisionSelfApprovalRejected(t *testing.T) {
	alice := auth.Principal{ID: "usr_alice", Kind: auth.KindHuman, Workspaces: []string{"ws_x"}}
	a := approvalFor(alice)
	err := AuthorizeDecision(alice, a)
	if err == nil {
		t.Fatal("expected error for self-approval (N4)")
	}
	de := err.(*DecisionAuthError)
	if de.StatusCode != 403 || de.Code != CodeSelfApproval {
		t.Errorf("got %d/%s want 403/%s", de.StatusCode, de.Code, CodeSelfApproval)
	}
}

func TestAuthorizeDecisionMissingWorkspace(t *testing.T) {
	bob := auth.Principal{ID: "usr_bob", Kind: auth.KindHuman, Workspaces: []string{"ws_y"}}
	a := approvalFor(auth.Principal{ID: "usr_alice"})
	err := AuthorizeDecision(bob, a)
	if err == nil {
		t.Fatal("expected error for missing workspace")
	}
	de := err.(*DecisionAuthError)
	if de.StatusCode != 403 || de.Code != CodeMissingWorkspace {
		t.Errorf("got %d/%s want 403/%s", de.StatusCode, de.Code, CodeMissingWorkspace)
	}
}

func TestAuthorizeDecisionHappyPath(t *testing.T) {
	bob := auth.Principal{ID: "usr_bob", Kind: auth.KindHuman, Workspaces: []string{"ws_x"}}
	a := approvalFor(auth.Principal{ID: "usr_alice"})
	if err := AuthorizeDecision(bob, a); err != nil {
		t.Errorf("expected nil, got %v", err)
	}
}

func TestSentinelErrors(t *testing.T) {
	// Smoke test: the sentinel errors are unique and non-nil.
	sentinels := []error{
		ErrDecisionNoPrincipal,
		ErrDecisionKindAgent,
		ErrDecisionSelfApproval,
		ErrDecisionMissingWorkspace,
	}
	for i, a := range sentinels {
		for j, b := range sentinels {
			if i != j && errors.Is(a, b) {
				t.Errorf("sentinels %d and %d alias", i, j)
			}
		}
	}
}
