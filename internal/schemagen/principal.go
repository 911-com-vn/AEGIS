package schemagen

// PrincipalKind discriminates humans from agents (arch §3.1).
type PrincipalKind string

const (
	PrincipalKindHuman PrincipalKind = "human"
	PrincipalKindAgent PrincipalKind = "agent"
)

// PrincipalStatus is the lifecycle state of a principal.
type PrincipalStatus string

const (
	PrincipalStatusActive    PrincipalStatus = "active"
	PrincipalStatusSuspended PrincipalStatus = "suspended"
	PrincipalStatusRetired   PrincipalStatus = "retired"
)

// Principal is the identity of every subject that can act on the system.
// Mirrors /schemas/identity/principal.v1.json.
type Principal struct {
	PrincipalID  string          `json:"principal_id"`
	Kind         PrincipalKind   `json:"kind"`
	TenantID     string          `json:"tenant_id"`
	DeptID       string          `json:"dept_id,omitempty"`
	Workspaces   []string        `json:"workspaces,omitempty"`
	Status       PrincipalStatus `json:"status"`
	DisplayName  string          `json:"display_name,omitempty"`
	Email        string          `json:"email,omitempty"`
}
