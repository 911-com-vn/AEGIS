package schemagen

import "time"

// AuditOutcome describes the result of the audited action.
type AuditOutcome string

const (
	AuditOutcomeOK        AuditOutcome = "ok"
	AuditOutcomeDenied    AuditOutcome = "denied"
	AuditOutcomeFailed    AuditOutcome = "failed"
	AuditOutcomeSafeAbort AuditOutcome = "safe_abort"
)

// AuditEvent is one row in audit_ledger (arch §20.4).
// Mirrors /schemas/audit/audit_event.v1.json.
// This is the type used by readers; writers use the DB row directly.
type AuditEvent struct {
	LedgerSeq      int64        `json:"ledger_seq"`
	OccurredAt     time.Time    `json:"occurred_at"`
	TenantID       string       `json:"tenant_id"`
	DeptID         string       `json:"dept_id,omitempty"`
	WorkspaceID    string       `json:"workspace_id"`
	TaskID         string       `json:"task_id,omitempty"`
	RunID          string       `json:"run_id,omitempty"`
	PrincipalID    string       `json:"principal_id"`
	AuthorityChain []string     `json:"authority_chain"`
	Action         string       `json:"action"`
	FeatureFlag    string       `json:"feature_flag,omitempty"`
	Command        string       `json:"command,omitempty"`
	Outcome        AuditOutcome `json:"outcome"`
	ApprovalID     string       `json:"approval_id,omitempty"`
	RunStartedBy   string       `json:"run_started_by,omitempty"`
	PrevHash       string       `json:"prev_hash,omitempty"`
}
