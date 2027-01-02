package approval

import (
	"errors"
	"strings"
	"testing"
)

func TestValidateApprovalText_RejectsBiDiAndNUL(t *testing.T) {
	// Clean ASCII & Vietnamese UTF-8 must pass.
	if err := ValidateApprovalText("Approve deploy v2.4", "Cập nhật cấu hình an toàn"); err != nil {
		t.Fatalf("clean text rejected: %v", err)
	}
	// U+202E (RIGHT-TO-LEFT OVERRIDE) Trojan Source spoofing must be rejected.
	if err := ValidateApprovalText("safe\u202ecmd"); !errors.Is(err, ErrUnsafeApprovalText) {
		t.Fatalf("expected ErrUnsafeApprovalText for U+202E, got %v", err)
	}
	// Zero-width format rune U+200B (\p{Cf}) must be rejected.
	if err := ValidateApprovalText("rm\u200b -rf /"); !errors.Is(err, ErrUnsafeApprovalText) {
		t.Fatalf("expected ErrUnsafeApprovalText for U+200B, got %v", err)
	}
	// NUL byte must be rejected.
	if err := ValidateApprovalText("git status\x00; rm -rf /"); !errors.Is(err, ErrUnsafeApprovalText) {
		t.Fatalf("expected ErrUnsafeApprovalText for NUL, got %v", err)
	}
	// Payload length threshold helper.
	if ApprovalPayloadExceedsLimit(strings.Repeat("a", 1500), 0) {
		t.Fatal("1500 runes should not exceed default limit")
	}
	if !ApprovalPayloadExceedsLimit(strings.Repeat("a", 1501), 0) {
		t.Fatal("1501 runes should exceed default limit")
	}
}

func TestDecisionSpec_SignVerifyAndStaleTarget(t *testing.T) {
	key := []byte("test-hmac-signing-key-32-bytes!!")
	spec := DecisionSpec{
		WorkspaceID:   "ws_prod",
		SourceRunID:   "run_01",
		Action:        "factory.apply",
		TargetID:      "fac_01",
		TargetVersion: "rev_7",
		ArgsSHA256:    CanonicalArgsSHA256([]byte(`{"budget":100}`)),
	}

	sig, err := SignDecisionSpec(key, spec)
	if err != nil {
		t.Fatalf("SignDecisionSpec failed: %v", err)
	}
	if err := VerifyDecisionSpec(key, spec, sig, "rev_7"); err != nil {
		t.Fatalf("VerifyDecisionSpec failed on valid spec: %v", err)
	}

	// Target mutated between proposal and approval -> strict staleness failure.
	if err := VerifyDecisionSpec(key, spec, sig, "rev_8"); !errors.Is(err, ErrStaleTarget) {
		t.Fatalf("expected ErrStaleTarget, got %v", err)
	}

	// Tampered action or args must fail signature verification.
	tampered := spec
	tampered.Action = "factory.delete"
	if err := VerifyDecisionSpec(key, tampered, sig, "rev_7"); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("expected ErrInvalidSignature on tampered spec, got %v", err)
	}

	// Wrong key or empty key must fail closed.
	if err := VerifyDecisionSpec([]byte("wrong-key"), spec, sig, "rev_7"); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("expected ErrInvalidSignature on wrong key, got %v", err)
	}
	if _, err := SignDecisionSpec(nil, spec); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("expected ErrInvalidSignature on empty key, got %v", err)
	}
}

func TestCrossRunConsentGate(t *testing.T) {
	gate := NewCrossRunConsentGate()

	// Same run proposing & applying -> rejected.
	if err := gate.Consume("prop_1", "run_A", "run_A", true); !errors.Is(err, ErrSameRunSelfApproval) {
		t.Fatalf("expected ErrSameRunSelfApproval, got %v", err)
	}
	// Diff not displayed -> rejected.
	if err := gate.Consume("prop_1", "run_A", "run_B", false); !errors.Is(err, ErrDiffNotDisplayed) {
		t.Fatalf("expected ErrDiffNotDisplayed, got %v", err)
	}
	// Empty identifiers -> rejected.
	if err := gate.Consume("", "run_A", "run_B", true); !errors.Is(err, ErrInvalidConsent) {
		t.Fatalf("expected ErrInvalidConsent, got %v", err)
	}
	// Valid cross-run consent -> succeeds once.
	if err := gate.Consume("prop_1", "run_A", "run_B", true); err != nil {
		t.Fatalf("valid consent failed: %v", err)
	}
	// Replay of the same proposal ID -> rejected.
	if err := gate.Consume("prop_1", "run_A", "run_C", true); !errors.Is(err, ErrConsentAlreadyConsumed) {
		t.Fatalf("expected ErrConsentAlreadyConsumed on replay, got %v", err)
	}
}
