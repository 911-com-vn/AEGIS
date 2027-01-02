package approval

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"
)

// DecisionSpecVersion identifies the canonical signing format (M3.3 / PC-03).
const DecisionSpecVersion = "decision-spec-v1"

// DefaultApprovalDisplayMaxRunes is the threshold above which approval cards
// must require expanding the full diff before approval (M3.3 / OB-05).
const DefaultApprovalDisplayMaxRunes = 1500

var (
	// ErrUnsafeApprovalText is returned when approval text contains NUL bytes
	// or invisible/BiDi Unicode Format runes (\p{Cf}, e.g. U+202E RLO).
	ErrUnsafeApprovalText = errors.New("approval: text contains unsafe control or BiDi format characters")
	// ErrInvalidSignature is returned when a decision-spec-v1 HMAC signature is
	// missing, malformed, signed with an empty key, or fails verification.
	ErrInvalidSignature = errors.New("approval: invalid decision-spec-v1 signature")
	// ErrStaleTarget is returned when the target version changed between
	// proposal signing and approval execution (strict staleness TOCTOU guard).
	ErrStaleTarget = errors.New("approval: stale target version")
	// ErrInvalidConsent is returned when required consent identifiers are empty.
	ErrInvalidConsent = errors.New("approval: invalid cross-run consent parameters")
	// ErrSameRunSelfApproval is returned when the run that proposed a change
	// attempts to consume its own consent gate (PC-04).
	ErrSameRunSelfApproval = errors.New("approval: same run cannot self-approve its own proposal")
	// ErrDiffNotDisplayed is returned when a change-consent gate is consumed
	// without proof that the diff was displayed to the approver.
	ErrDiffNotDisplayed = errors.New("approval: diff must be displayed before consent")
	// ErrConsentAlreadyConsumed is returned on replay of a single-use consent gate.
	ErrConsentAlreadyConsumed = errors.New("approval: consent already consumed")
)

// ValidateApprovalText rejects any NUL byte (0x00) or Unicode Format rune
// (\p{Cf}, including Trojan Source / BiDi override characters such as U+202E)
// across all supplied approval card fields.
func ValidateApprovalText(fields ...string) error {
	for _, field := range fields {
		if strings.IndexByte(field, 0) >= 0 {
			return fmt.Errorf("%w: NUL byte", ErrUnsafeApprovalText)
		}
		for _, r := range field {
			if unicode.Is(unicode.Cf, r) {
				return fmt.Errorf("%w: U+%04X", ErrUnsafeApprovalText, r)
			}
		}
	}
	return nil
}

// ApprovalPayloadExceedsLimit reports whether text exceeds maxRunes (defaulting
// to DefaultApprovalDisplayMaxRunes when maxRunes <= 0).
func ApprovalPayloadExceedsLimit(text string, maxRunes int) bool {
	if maxRunes <= 0 {
		maxRunes = DefaultApprovalDisplayMaxRunes
	}
	return utf8.RuneCountInString(text) > maxRunes
}

// DecisionSpec is the canonical signed snapshot bound to an approval decision.
type DecisionSpec struct {
	Version       string `json:"v"`
	WorkspaceID   string `json:"ws"`
	SourceRunID   string `json:"src_run"`
	Action        string `json:"action"`
	TargetID      string `json:"target_id"`
	TargetVersion string `json:"target_ver"`
	ArgsSHA256    string `json:"args_sha256"`
}

// CanonicalArgsSHA256 returns the lowercase hex SHA-256 digest of args.
func CanonicalArgsSHA256(args []byte) string {
	sum := sha256.Sum256(args)
	return hex.EncodeToString(sum[:])
}

func canonicalDecisionPayload(spec DecisionSpec) ([]byte, error) {
	if spec.Version == "" {
		spec.Version = DecisionSpecVersion
	}
	if spec.Version != DecisionSpecVersion {
		return nil, fmt.Errorf("%w: unsupported version %q", ErrInvalidSignature, spec.Version)
	}
	if err := ValidateApprovalText(
		spec.WorkspaceID, spec.SourceRunID, spec.Action,
		spec.TargetID, spec.TargetVersion, spec.ArgsSHA256,
	); err != nil {
		return nil, err
	}
	if spec.WorkspaceID == "" || spec.Action == "" || spec.TargetID == "" || spec.TargetVersion == "" {
		return nil, fmt.Errorf("%w: missing required spec fields", ErrInvalidSignature)
	}
	return json.Marshal(spec)
}

// SignDecisionSpec computes a hex-encoded HMAC-SHA256 over the canonical
// decision-spec-v1 payload.
func SignDecisionSpec(key []byte, spec DecisionSpec) (string, error) {
	if len(key) == 0 {
		return "", fmt.Errorf("%w: empty signing key", ErrInvalidSignature)
	}
	payload, err := canonicalDecisionPayload(spec)
	if err != nil {
		return "", err
	}
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write(payload)
	return hex.EncodeToString(mac.Sum(nil)), nil
}

// VerifyDecisionSpec verifies both the constant-time HMAC-SHA256 signature and
// strict target version freshness (currentTargetVersion == spec.TargetVersion).
func VerifyDecisionSpec(key []byte, spec DecisionSpec, sig, currentTargetVersion string) error {
	expectedHex, err := SignDecisionSpec(key, spec)
	if err != nil {
		return err
	}
	got, err := hex.DecodeString(strings.TrimSpace(sig))
	if err != nil || len(got) != sha256.Size {
		return fmt.Errorf("%w: malformed hex", ErrInvalidSignature)
	}
	want, _ := hex.DecodeString(expectedHex)
	if !hmac.Equal(got, want) {
		return ErrInvalidSignature
	}
	if currentTargetVersion == "" || currentTargetVersion != spec.TargetVersion {
		return fmt.Errorf("%w: expected %q, current %q", ErrStaleTarget, spec.TargetVersion, currentTargetVersion)
	}
	return nil
}

// CrossRunConsentGate enforces single-use cross-run consent for self-modifying
// proposals (factory.yaml, worker.md, playbooks): the proposing run cannot
// approve/apply its own change, the diff must have been displayed, and each
// proposal ID can be consumed at most once.
type CrossRunConsentGate struct {
	mu       sync.Mutex
	consumed map[string]struct{}
}

// NewCrossRunConsentGate constructs an empty CrossRunConsentGate.
func NewCrossRunConsentGate() *CrossRunConsentGate {
	return &CrossRunConsentGate{consumed: make(map[string]struct{})}
}

// Consume validates and permanently consumes a cross-run consent token.
func (g *CrossRunConsentGate) Consume(proposalID, sourceRunID, actorRunID string, hasDisplayedDiff bool) error {
	proposalID = strings.TrimSpace(proposalID)
	sourceRunID = strings.TrimSpace(sourceRunID)
	actorRunID = strings.TrimSpace(actorRunID)
	if proposalID == "" || sourceRunID == "" || actorRunID == "" {
		return ErrInvalidConsent
	}
	if sourceRunID == actorRunID {
		return ErrSameRunSelfApproval
	}
	if !hasDisplayedDiff {
		return ErrDiffNotDisplayed
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.consumed == nil {
		g.consumed = make(map[string]struct{})
	}
	if _, exists := g.consumed[proposalID]; exists {
		return ErrConsentAlreadyConsumed
	}
	g.consumed[proposalID] = struct{}{}
	return nil
}
