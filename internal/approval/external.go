package approval

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/aegis/aegis/internal/capability"
)

// F5-Δ1: external systems that may decide approvals over a signed webhook.
// Design: docs/superpowers/specs/2026-12-26-aegis-approval-webhook-design.md.

const (
	ExternalApprove = "approve"
	ExternalDeny    = "deny"

	minDeciderSecret = 32
	// decisionClockSkew is how far X-AEGIS-Timestamp may be from the gateway.
	decisionClockSkew = 5 * time.Minute
)

var deciderIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)

// ExternalDecider is one external system of one workspace. It is an
// integration, not a person, so it gets only what is listed here.
type ExternalDecider struct {
	ID        string   `yaml:"id"`
	SecretEnv string   `yaml:"secret_env"`
	Actions   []string `yaml:"actions"`
	// Decisions defaults to deny only.
	Decisions []string `yaml:"decisions,omitempty"`
	// MaxRisk is write.local or write.shared (the default).
	MaxRisk capability.RiskClass `yaml:"max_risk,omitempty"`

	WorkspaceID string `yaml:"-"`
	secret      []byte
}

// Deciders returns the usable external deciders by id and one error for each
// entry that is disabled. getenv resolves secret_env.
func (c *RoutingConfig) Deciders(getenv func(string) string) (map[string]ExternalDecider, []error) {
	out := map[string]ExternalDecider{}
	var errs []error
	if c == nil {
		return out, nil
	}
	count := map[string]int{}
	for _, r := range c.Routes {
		for _, d := range r.ExternalDeciders {
			count[d.ID]++
		}
	}
	for _, r := range c.Routes {
		for _, d := range r.ExternalDeciders {
			d.WorkspaceID = r.WorkspaceID
			err := d.load(getenv)
			// Which workspace a repeated id belongs to would be a guess.
			if err == nil && count[d.ID] > 1 {
				err = fmt.Errorf("id is used more than once")
			}
			if err != nil {
				errs = append(errs, fmt.Errorf("external decider %q of %q disabled: %w", d.ID, r.WorkspaceID, err))
				continue
			}
			out[d.ID] = d
		}
	}
	return out, errs
}

func (d *ExternalDecider) load(getenv func(string) string) error {
	if !deciderIDPattern.MatchString(d.ID) {
		return fmt.Errorf("id must match %s", deciderIDPattern)
	}
	if d.WorkspaceID == "" {
		return fmt.Errorf("route has no workspace_id")
	}
	if len(d.Actions) == 0 || slices.ContainsFunc(d.Actions, func(a string) bool { return strings.Contains(a, "*") }) {
		return fmt.Errorf("actions must list each action, without wildcards")
	}
	if len(d.Decisions) == 0 {
		d.Decisions = []string{ExternalDeny}
	}
	for _, v := range d.Decisions {
		if v != ExternalApprove && v != ExternalDeny {
			return fmt.Errorf("decisions must be approve or deny")
		}
	}
	switch d.MaxRisk {
	case "":
		d.MaxRisk = capability.RiskWriteShared
	case capability.RiskWriteLocal, capability.RiskWriteShared:
	default:
		return fmt.Errorf("max_risk must be write.local or write.shared")
	}
	if d.SecretEnv != "" {
		d.secret = []byte(getenv(d.SecretEnv))
	}
	if len(d.secret) < minDeciderSecret {
		return fmt.Errorf("the variable named by secret_env must hold at least %d bytes", minDeciderSecret)
	}
	return nil
}

// Allows reports whether d may take this decision on a. Some approvals need a
// person or an answer a webhook cannot give, whatever the configuration says.
func (d ExternalDecider) Allows(a capability.Approval, decision string) bool {
	if a.Action == "factory.improvement" || strings.HasPrefix(a.Action, "acp.permission:") {
		return false
	}
	switch a.RiskClass {
	case capability.RiskWriteLocal:
	case capability.RiskWriteShared:
		if d.MaxRisk != capability.RiskWriteShared {
			return false
		}
	default:
		return false
	}
	return slices.Contains(d.Actions, a.Action) && slices.Contains(d.Decisions, decision)
}

// SignDecision is the signature an external decider puts in X-AEGIS-Signature.
// The "in.v1" prefix keeps it apart from the signatures the gateway itself
// sends, so a notification cannot be posted back as a decision.
func SignDecision(secret []byte, deciderID, timestamp string, body []byte) string {
	mac := hmac.New(sha256.New, secret)
	fmt.Fprintf(mac, "in.v1\n%s\n%s\n", deciderID, timestamp)
	mac.Write(body)
	return "v1=" + hex.EncodeToString(mac.Sum(nil))
}

// Verify checks the timestamp (unix seconds) and the signature of one request.
func (d ExternalDecider) Verify(timestamp, signature string, body []byte, now time.Time) bool {
	sec, err := strconv.ParseInt(timestamp, 10, 64)
	if err != nil || len(d.secret) < minDeciderSecret {
		return false
	}
	if age := now.Sub(time.Unix(sec, 0)); age > decisionClockSkew || age < -decisionClockSkew {
		return false
	}
	return hmac.Equal([]byte(SignDecision(d.secret, d.ID, timestamp, body)), []byte(signature))
}
