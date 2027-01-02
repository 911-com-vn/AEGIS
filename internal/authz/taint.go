package authz

import (
	"errors"
	"fmt"
	"sort"
	"strings"
)

// TrustTier classifies the provenance trust level of a run, work item,
// proposal, or automation (M3.1 / 911-679).
type TrustTier string

const (
	TrustTierStandard       TrustTier = "standard"
	TrustTierLowTrust       TrustTier = "low_trust"
	TrustTierLowTrustReview TrustTier = "low_trust_review"
)

var (
	// ErrLowTrustWriteForbidden is returned (HTTP 403) when a quarantined
	// low_trust_review principal/run attempts to write to a standard resource.
	ErrLowTrustWriteForbidden = errors.New("authz: low_trust_review write to standard workspace forbidden")

	// ErrTrustTierMixConflict is returned (HTTP 409) when attempting to mix
	// a low_trust_review turn/member into a standard team or session.
	ErrTrustTierMixConflict = errors.New("authz: cannot mix low_trust_review into standard session/team")

	// ErrTaintClearApprovalRequired is returned when clearing origin_taint
	// without an explicit human approval record (D7).
	ErrTaintClearApprovalRequired = errors.New("authz: clearing origin_taint requires explicit human approval")
)

// Valid reports whether t is a recognized TrustTier.
func (t TrustTier) Valid() bool {
	return t == TrustTierStandard || t == TrustTierLowTrust || t == TrustTierLowTrustReview
}

// rank returns a higher integer for less-trusted tiers so LeastTrustedTier
// always picks the stricter containment level.
func (t TrustTier) rank() int {
	switch t {
	case TrustTierLowTrustReview:
		return 2
	case TrustTierLowTrust:
		return 1
	case TrustTierStandard:
		return 0
	default:
		// Fail closed: unknown tier is treated as strictest quarantine.
		return 2
	}
}

// LeastTrustedTier returns the more restrictive (lower-trust) of two tiers.
func LeastTrustedTier(a, b TrustTier) TrustTier {
	if a.rank() >= b.rank() {
		if !a.Valid() {
			return TrustTierLowTrustReview
		}
		return a
	}
	if !b.Valid() {
		return TrustTierLowTrustReview
	}
	return b
}

// MergeOriginTaint performs a monotonic set-union of existing and incoming
// origin taint markers (e.g. "webhook:github_fork", "mcp:external").
// Existing markers are never dropped by this operation; output is sorted and
// deduplicated for deterministic JSONB persistence.
func MergeOriginTaint(existing, incoming []string) []string {
	seen := make(map[string]struct{}, len(existing)+len(incoming))
	for _, s := range existing {
		if t := strings.TrimSpace(s); t != "" {
			seen[t] = struct{}{}
		}
	}
	for _, s := range incoming {
		if t := strings.TrimSpace(s); t != "" {
			seen[t] = struct{}{}
		}
	}
	if len(seen) == 0 {
		return []string{}
	}
	out := make([]string, 0, len(seen))
	for k := range seen {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// ClearOriginTaintWithApproval is the only sanctioned path to clear taint
// markers; it fails closed unless a non-empty human approval ID and human
// approver principal are recorded (D7).
func ClearOriginTaintWithApproval(existing []string, humanApprovalID, approvedBy string) ([]string, error) {
	if strings.TrimSpace(humanApprovalID) == "" || strings.TrimSpace(approvedBy) == "" {
		return MergeOriginTaint(existing, nil), ErrTaintClearApprovalRequired
	}
	return []string{}, nil
}

// MixTurnScopes implements Least-Trusted Turn Mixing: when a second principal
// or lower-trust source steers/follows up an open run, the effective turn
// scopes shrink strictly to the intersection of currentTurnScopes and
// senderScopes.
func MixTurnScopes(currentTurnScopes, senderScopes []string) []string {
	if len(currentTurnScopes) == 0 || len(senderScopes) == 0 {
		return []string{}
	}
	senderSet := make(map[string]struct{}, len(senderScopes))
	for _, s := range senderScopes {
		if t := strings.TrimSpace(s); t != "" {
			senderSet[t] = struct{}{}
		}
	}
	seen := make(map[string]struct{}, len(currentTurnScopes))
	out := make([]string, 0, len(currentTurnScopes))
	for _, c := range currentTurnScopes {
		t := strings.TrimSpace(c)
		if t == "" {
			continue
		}
		if _, ok := senderSet[t]; ok {
			if _, dup := seen[t]; !dup {
				seen[t] = struct{}{}
				out = append(out, t)
			}
		}
	}
	sort.Strings(out)
	return out
}

// CheckQuarantineWrite enforces that a low_trust_review run/actor cannot write
// directly to a standard workspace resource before human review (HTTP 403).
func CheckQuarantineWrite(actorTier, targetWorkspaceTier TrustTier) error {
	if !actorTier.Valid() {
		return fmt.Errorf("%w: unknown actor tier %q", ErrLowTrustWriteForbidden, actorTier)
	}
	if actorTier == TrustTierLowTrustReview && targetWorkspaceTier == TrustTierStandard {
		return ErrLowTrustWriteForbidden
	}
	return nil
}

// CheckTrustTierMix rejects mixing a low_trust_review run/member directly into
// a standard team or session (HTTP 409 anti-mix).
func CheckTrustTierMix(sessionTier, incomingTier TrustTier) error {
	if !sessionTier.Valid() || !incomingTier.Valid() {
		return ErrTrustTierMixConflict
	}
	if sessionTier == TrustTierStandard && incomingTier == TrustTierLowTrustReview {
		return ErrTrustTierMixConflict
	}
	if sessionTier == TrustTierLowTrustReview && incomingTier == TrustTierStandard {
		return ErrTrustTierMixConflict
	}
	return nil
}
