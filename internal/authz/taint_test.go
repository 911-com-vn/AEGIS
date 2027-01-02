package authz

import (
	"errors"
	"reflect"
	"testing"
)

func TestMergeOriginTaintMonotonicPipeline(t *testing.T) {
	// Webhook -> Work Item -> Factory Proposal must retain all prior taint markers.
	webhookTaint := MergeOriginTaint(nil, []string{"webhook:github_pr_fork"})
	wiTaint := MergeOriginTaint(webhookTaint, []string{"mcp:external_docs"})
	proposalTaint := MergeOriginTaint(wiTaint, []string{"webhook:github_pr_fork", "followup:external_email"})

	want := []string{"followup:external_email", "mcp:external_docs", "webhook:github_pr_fork"}
	if !reflect.DeepEqual(proposalTaint, want) {
		t.Fatalf("proposalTaint = %v, want %v", proposalTaint, want)
	}

	// Clearing without human approval must fail closed and retain existing taint.
	kept, err := ClearOriginTaintWithApproval(proposalTaint, "", "agent:auto")
	if !errors.Is(err, ErrTaintClearApprovalRequired) {
		t.Fatalf("expected ErrTaintClearApprovalRequired, got %v", err)
	}
	if !reflect.DeepEqual(kept, want) {
		t.Fatalf("kept = %v, want %v", kept, want)
	}

	// Explicit human approval clears taint.
	cleared, err := ClearOriginTaintWithApproval(proposalTaint, "apr_01TEST", "usr_admin")
	if err != nil || len(cleared) != 0 {
		t.Fatalf("expected cleared empty slice, got %v err=%v", cleared, err)
	}
}

func TestMixTurnScopesLeastTrusted(t *testing.T) {
	adminScopes := []string{"repo:read", "repo:write", "factory:approve", "run:steer"}
	readOnlyUserB := []string{"repo:read", "run:steer"}

	effective := MixTurnScopes(adminScopes, readOnlyUserB)
	want := []string{"repo:read", "run:steer"}
	if !reflect.DeepEqual(effective, want) {
		t.Fatalf("effective = %v, want %v", effective, want)
	}

	// Disjoint scopes yield empty set (fail-closed).
	empty := MixTurnScopes(adminScopes, []string{"billing:view"})
	if len(empty) != 0 {
		t.Fatalf("expected empty intersection, got %v", empty)
	}
}

func TestQuarantineWriteAndAntiMix(t *testing.T) {
	if err := CheckQuarantineWrite(TrustTierLowTrustReview, TrustTierStandard); !errors.Is(err, ErrLowTrustWriteForbidden) {
		t.Fatalf("expected ErrLowTrustWriteForbidden, got %v", err)
	}
	if err := CheckQuarantineWrite(TrustTierStandard, TrustTierStandard); err != nil {
		t.Fatalf("standard -> standard should pass, got %v", err)
	}
	if err := CheckQuarantineWrite(TrustTierLowTrustReview, TrustTierLowTrustReview); err != nil {
		t.Fatalf("low_trust_review -> low_trust_review should pass, got %v", err)
	}
	if err := CheckTrustTierMix(TrustTierStandard, TrustTierLowTrustReview); !errors.Is(err, ErrTrustTierMixConflict) {
		t.Fatalf("expected ErrTrustTierMixConflict, got %v", err)
	}
	if got := LeastTrustedTier(TrustTierStandard, TrustTierLowTrustReview); got != TrustTierLowTrustReview {
		t.Fatalf("LeastTrustedTier = %q, want low_trust_review", got)
	}
}
