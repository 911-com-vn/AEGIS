// Package router (decision_auth.go) — P0-C3 fix.
//
// Authorization checks for the approval decision endpoint. The prior
// implementation hardcoded the decider identity ("usr_webhook" /
// "usr_webui") and ran no checks on the verified principal —
// meaning any authenticated bearer could approve any pending approval
// in any workspace, and an agent bearer could approve its own request
// (the A8 / N4 / S7 self-approval hole). This file moves the
// authorization out of the handler and into a typed helper so each
// reason maps cleanly to an HTTP status code.
//
// Authority-chain (N5) tracking is the next TODO — the F6 plan
// specified internal/identity/authority_chain.go which was never
// created (see F0–F11 review). When that lands, extend this helper
// to also reject when the decider is in the chain. For now we
// reject direct self-approval and KindAgent.
package router

import (
	"errors"
	"fmt"

	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/capability"
)

// DecisionAuthError is a typed error so handlers can map to the right
// HTTP status. The pattern (single struct, multiple named sentinel
// errors) keeps the call site at the handler tiny.
type DecisionAuthError struct {
	StatusCode int    // 401 or 403
	Code       string // machine-readable code
	Message    string // human-readable
	Cause      error  // optional wrapped error
}

func (e *DecisionAuthError) Error() string {
	if e.Cause != nil {
		return fmt.Sprintf("%s: %s: %v", e.Code, e.Message, e.Cause)
	}
	return fmt.Sprintf("%s: %s", e.Code, e.Message)
}

func (e *DecisionAuthError) Unwrap() error { return e.Cause }

// Decision authz error codes — exported for handler tests.
const (
	CodeNoPrincipal      = "decision.no_principal"
	CodeAgentDecider     = "decision.kind_agent"
	CodeSelfApproval     = "decision.self_approval"
	CodeMissingWorkspace = "decision.missing_workspace"
	CodeUnknownApproval  = "decision.unknown_approval"

	CodeRequesterMismatch = "approval.requester_mismatch"
)

func errNoPrincipal() *DecisionAuthError {
	return &DecisionAuthError{StatusCode: 401, Code: CodeNoPrincipal, Message: "no verified principal on request context (auth middleware did not run)"}
}
func errAgentDecider() *DecisionAuthError {
	return &DecisionAuthError{StatusCode: 403, Code: CodeAgentDecider, Message: "agents cannot approve (S7)"}
}
func errSelfApproval() *DecisionAuthError {
	return &DecisionAuthError{StatusCode: 403, Code: CodeSelfApproval, Message: "self-approval is not permitted (N4)"}
}
func errRequesterMismatch() *DecisionAuthError {
	return &DecisionAuthError{StatusCode: 403, Code: CodeRequesterMismatch, Message: "principal_id must match the authenticated principal"}
}
func errMissingWorkspace(ws string) *DecisionAuthError {
	return &DecisionAuthError{StatusCode: 403, Code: CodeMissingWorkspace,
		Message: fmt.Sprintf("decider does not have access to workspace %q", ws)}
}

// AuthorizeDecision validates the verified principal against the
// approval record. Returns nil on success, a *DecisionAuthError
// otherwise. The caller maps StatusCode to the HTTP response.
//
// Checks (in order, short-circuiting):
//   1. principal.ID != "" (auth middleware must have run)
//   2. principal.Kind != KindAgent (S7 — agents can't approve)
//   3. principal.ID != approval.PrincipalID (N4 — no self-approval)
//   4. principal.HasWorkspaceAccess(approval.WorkspaceID)
//
// The 3rd check is the most important: it prevents an agent (or a
// compromised human) from approving their own request. F4 puts the
// requester's ID in approval.PrincipalID; the spec §3.5 N4 invariant
// is that the decider must be DIFFERENT from the requester.
func AuthorizeDecision(p auth.Principal, a capability.Approval) error {
	if p.ID == "" {
		return errNoPrincipal()
	}
	if p.Kind == auth.KindAgent {
		return errAgentDecider()
	}
	if p.ID == a.PrincipalID {
		return errSelfApproval()
	}
	// A8 / N5: forbid approval by any principal present in authority_chain.
	for _, id := range a.AuthorityChain {
		if id != "" && id == p.ID {
			return errSelfApproval()
		}
	}
	if !p.HasWorkspaceAccess(a.WorkspaceID) {
		return errMissingWorkspace(a.WorkspaceID)
	}
	return nil
}

// Sentinel-error style helper for tests / error wrapping.
var (
	ErrDecisionNoPrincipal     = errors.New("decision.no_principal")
	ErrDecisionKindAgent        = errors.New("decision.kind_agent")
	ErrDecisionSelfApproval     = errors.New("decision.self_approval")
	ErrDecisionMissingWorkspace = errors.New("decision.missing_workspace")
)
