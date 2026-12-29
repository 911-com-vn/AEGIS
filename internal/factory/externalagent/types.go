package externalagent

import (
	"errors"
	"time"
)

// DF-11..DF-13: External Agents (BYOA / A2A 1.0) domain model inspired by Dify
// services/external_agents/README.md.

var (
	ErrRevisionConflict = errors.New("revision_conflict")
	ErrNotFound         = errors.New("external_agent_not_found")
	ErrDisabled         = errors.New("external_agents_disabled")
	ErrTombstoned       = errors.New("entity_deleted_tombstoned")
	ErrUnknownNoRetry   = errors.New("remote_submission_unknown_no_retry")
)

// LocalWaitState tracks AEGIS's local wait independently of remote task completion (DF-12).
type LocalWaitState string

const (
	WaitPending   LocalWaitState = "pending"
	WaitWaiting   LocalWaitState = "waiting"
	WaitStopped   LocalWaitState = "stopped"
	WaitCompleted LocalWaitState = "completed"
	WaitFailed    LocalWaitState = "failed"
	WaitUnknown   LocalWaitState = "unknown"
)

// Head is the mutable asset record pointing to an immutable Revision.
type Head struct {
	ID               string    `json:"id"`
	WorkspaceID      string    `json:"workspace_id"`
	DisplayName      string    `json:"display_name"`
	ActiveRevisionID string    `json:"active_revision_id,omitempty"`
	ActiveRevisionNo int       `json:"active_revision_no"`
	Enabled          bool      `json:"enabled"`
	BindingEpoch     int64     `json:"binding_epoch"`
	CreatedAt        time.Time `json:"created_at"`
	UpdatedAt        time.Time `json:"updated_at"`
}

// Revision is an immutable verified connection identity (DF-11).
// SecretRef is write-only and never serialized to API DTOs.
type Revision struct {
	ID          string         `json:"id"`
	AgentID     string         `json:"agent_id"`
	RevisionNo  int            `json:"revision_no"`
	EndpointURL string         `json:"endpoint_url"`
	AuthKind    string         `json:"auth_kind"` // none | bearer
	SecretRef   string         `json:"-"`
	HasCred     bool           `json:"has_credential"`
	Card        map[string]any `json:"card,omitempty"`
	SavedBy     string         `json:"saved_by"`
	SavedAt     time.Time      `json:"saved_at"`
	VerifiedAt  *time.Time     `json:"verified_at,omitempty"`
}

// Invocation tracks 6 independent facts (DF-12) and nullable usage provenance (DF-13).
type Invocation struct {
	ID              string         `json:"id"`
	WorkspaceID     string         `json:"workspace_id"`
	AgentID         string         `json:"agent_id"`
	RevisionID      string         `json:"revision_id"`
	BindingEpoch    int64          `json:"binding_epoch"`
	RemoteTaskID    string         `json:"remote_task_id,omitempty"`
	LocalWaitState  LocalWaitState `json:"local_wait_state"`
	RemoteTaskState string         `json:"remote_task_state"`
	CancelOutcome   string         `json:"cancel_outcome"`
	TraceRef        string         `json:"trace_ref,omitempty"`
	ExporterAck     string         `json:"exporter_ack"`
	InputTokens     *int           `json:"input_tokens"`  // nil = unknown; 0 = known zero
	OutputTokens    *int           `json:"output_tokens"` // nil = unknown; 0 = known zero
	IdempotencyKey  string         `json:"idempotency_key"`
	CreatedAt       time.Time      `json:"created_at"`
	UpdatedAt       time.Time      `json:"updated_at"`
}

// RollupTokens implements DF-13 honest usage provenance: if ANY attempt in the
// chain lacks trustworthy reported usage (nil), the rolled-up total MUST be nil.
// A known zero (0) is preserved accurately.
func RollupTokens(attempts []Invocation) *int {
	if len(attempts) == 0 {
		return nil
	}
	total := 0
	for _, a := range attempts {
		if a.InputTokens == nil || a.OutputTokens == nil {
			return nil
		}
		total += *a.InputTokens + *a.OutputTokens
	}
	return &total
}

// RuntimeFlags controls admission vs drain-while-disabled reconciliation (DF-13).
type RuntimeFlags struct {
	Enabled            bool
	DrainWhileDisabled bool
}

func (f RuntimeFlags) AllowNewAdmission() bool { return f.Enabled }
func (f RuntimeFlags) AllowReconcile() bool    { return f.Enabled || f.DrainWhileDisabled }
