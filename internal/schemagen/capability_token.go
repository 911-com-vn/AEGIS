package schemagen

import "time"

// DispatchCapability scopes what an agent can dispatch (arch §4.2).
type DispatchCapability struct {
	Profiles      []string `json:"profiles"`
	Engines       []string `json:"engines"`
	Nodes         []string `json:"nodes,omitempty"`
	MaxConcurrent int      `json:"max_concurrent"`
}

// InterruptCapability scopes what an agent can interrupt.
type InterruptCapability struct {
	Scope string `json:"scope,omitempty"` // "own_subtree" | "none"
}

// ApproveCapability scopes what risk an agent may approve.
// NB: agent tokens MUST have max_risk <= write.local (S7).
type ApproveCapability struct {
	MaxRisk string `json:"max_risk,omitempty"` // "none" | "read" | "write.local"
}

// DelegateCapability scopes whether the agent can issue tokens to children.
type DelegateCapability struct {
	MaxDepth int `json:"max_depth,omitempty"` // 0..3 (D2)
}

// Capabilities groups all capability scopes for a single token.
type Capabilities struct {
	Dispatch  DispatchCapability  `json:"dispatch"`
	Interrupt InterruptCapability `json:"interrupt,omitempty"`
	Approve   ApproveCapability   `json:"approve,omitempty"`
	Delegate  DelegateCapability  `json:"delegate,omitempty"`
	Lease     bool                `json:"lease,omitempty"`
}

// Budget is the per-task spending cap. Shared across the whole task tree (D3).
type Budget struct {
	MaxUSDPerTask  float64 `json:"max_usd_per_task,omitempty"`
	MaxRunsPerTask int     `json:"max_runs_per_task,omitempty"`
}

// CapabilityToken is held by an agent principal (arch §4.2).
// Mirrors /schemas/identity/capability_token.v1.json.
type CapabilityToken struct {
	PrincipalID    string        `json:"principal_id"`
	Kind           PrincipalKind `json:"kind"`
	AuthorityChain []string      `json:"authority_chain"`
	TenantID       string        `json:"tenant_id"`
	DeptID         string        `json:"dept_id,omitempty"`
	Workspaces     []string      `json:"workspaces,omitempty"`
	Capabilities   Capabilities  `json:"capabilities"`
	Budget         Budget        `json:"budget,omitempty"`
	ExpiresAt      time.Time     `json:"expires_at"`
	Signature      string        `json:"signature,omitempty"`
}
