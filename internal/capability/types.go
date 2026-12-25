// Package capability provides types, issuance, and verification for F4.
package capability

import (
    "encoding/json"
    "errors"
    "fmt"
    "regexp"
    "time"
)

// Scope is the set of action scopes a capability grants.
type Scope []string

// RiskClass per spec §F4.2 S7 + F4 design D1.
type RiskClass string

const (
    RiskRead        RiskClass = "read"
    RiskWriteLocal  RiskClass = "write.local"
    RiskWriteShared RiskClass = "write.shared"
    RiskEgress      RiskClass = "egress"
    RiskDestructive RiskClass = "destructive"
)

// Valid reports whether the risk class is one of the allowed values.
func (r RiskClass) Valid() bool {
    switch r {
    case RiskRead, RiskWriteLocal, RiskWriteShared, RiskEgress, RiskDestructive:
        return true
    }
    return false
}

// Claims is the decoded JWT payload for a capability token.
type Claims struct {
    Subject        string    `json:"sub"`
    Workspace      string    `json:"workspace_id"`
    Scope          Scope      `json:"scope"`
    RiskClass      RiskClass  `json:"risk_class"`
    Depth          int        `json:"depth"`
    MaxDepth       int        `json:"max_depth"`
    ParentTokenID  string     `json:"parent_token_id,omitempty"`
    AuthorityChain []string   `json:"authority_chain"`
    IssuedAt       time.Time `json:"iat"`
    ExpiresAt      time.Time `json:"exp"`

    // BudgetID — F6 D3. Empty for F4-only tokens; F6 issuance
    // propagates parent's BudgetID unchanged so all nodes of the
    // agent tree draw from the same TaskBudget.
    BudgetID string `json:"budget_id,omitempty"`

    // Roles / Tags — F12 D3. Attenuated on derived tokens via
    // AttenuateStrings (subset invariant). Used by authz to scope
    // which resources a capability can reach.
    Roles []string `json:"roles,omitempty"`
    Tags  []string `json:"tags,omitempty"`

    // F20-F5: pin a capability token to one factory/work item/run so an
    // artifact write or decision cannot cross scope.
    FactoryID  string `json:"factory_id,omitempty"`
    WorkItemID string `json:"work_item_id,omitempty"`
    StageRunID string `json:"stage_run_id,omitempty"`
    RunID      string `json:"run_id,omitempty"`
}

var (
    reSubject = regexp.MustCompile(`^(usr|agt)_[a-z0-9_]+$`)
    reWS      = regexp.MustCompile(`^ws_[a-z0-9_]+$`)
)

// Validate enforces the spec §F4.3 ID + risk-class contracts.
// It does NOT check ExpiresAt vs now — that's the verifier's job
// (a token may be issued with an already-expired expires_at for
// test fixtures; minting a token with expires_at <= issued_at is
// the issuer's separate "expires_at must be after issued_at" check,
// not Validate's).
func (c *Claims) Validate() error {
    if !reSubject.MatchString(c.Subject) {
        return fmt.Errorf("invalid subject id: %q", c.Subject)
    }
    if !reWS.MatchString(c.Workspace) {
        return fmt.Errorf("invalid workspace id: %q", c.Workspace)
    }
    if !c.RiskClass.Valid() {
        return fmt.Errorf("invalid risk class: %q", c.RiskClass)
    }
    if c.MaxDepth < 0 {
        return errors.New("max_depth must be non-negative")
    }
    if c.Depth < 0 || c.Depth > c.MaxDepth {
        return errors.New("depth must be in [0, max_depth]")
    }
    return nil
}

// MarshalJSON for Scope emits a JSON array.
func (s Scope) MarshalJSON() ([]byte, error) {
    if s == nil {
        return []byte("[]"), nil
    }
    return json.Marshal([]string(s))
}

// UnmarshalJSON for Scope accepts a JSON array.
func (s *Scope) UnmarshalJSON(data []byte) error {
    var arr []string
    if err := json.Unmarshal(data, &arr); err != nil {
        return err
    }
    *s = arr
    return nil
}
