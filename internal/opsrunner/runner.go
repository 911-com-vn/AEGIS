// Package opsrunner implements the minimal Profile A (Business Ops) structured
// step executor, reusing F21 dynamic DB writes, approval gates, DLP outbound
// notifications, and append-only audit logging.
package opsrunner

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// ErrApprovalRequired indicates execution paused awaiting a human decision.
var ErrApprovalRequired = errors.New("opsrunner: approval required")

// StepKind identifies a supported Profile A step.
type StepKind string

const (
	StepRecordWrite  StepKind = "record_write"
	StepApprovalGate StepKind = "approval_gate"
	StepNotify       StepKind = "notify"
)

// Step defines one deterministic Business Ops step.
type Step struct {
	ID       string         `json:"id"`
	Kind     StepKind       `json:"kind"`
	Table    string         `json:"table,omitempty"`
	Provider string         `json:"provider,omitempty"`
	Question string         `json:"question,omitempty"`
	Payload  map[string]any `json:"payload,omitempty"`
	Message  string         `json:"message,omitempty"`
}

// Plan represents a Profile A run.
type Plan struct {
	RunID       string `json:"run_id"`
	WorkspaceID string `json:"workspace_id"`
	PrincipalID string `json:"principal_id"`
	Steps       []Step `json:"steps"`
}

// RecordWriter writes a business record (backed by workspace/data transactional outbox).
type RecordWriter interface {
	WriteRecord(ctx context.Context, workspaceID, table string, payload map[string]any) (string, error)
}

// ApprovalGate checks or requests human approval before side effects continue.
type ApprovalGate interface {
	CheckApproval(ctx context.Context, runID, workspaceID, stepID, reason string) (approved bool, approvalID string, err error)
}

// OutboundNotifier sends a DLP-checked outbound message with attribution.
type OutboundNotifier interface {
	SendNotification(ctx context.Context, runID, workspaceID, message string) error
}

// AuditLogger appends Profile A execution events to the audit ledger.
type AuditLogger interface {
	Record(ctx context.Context, workspaceID, runID, principalID, action, outcome, detail string) error
}

// StepResult captures the outcome of one executed step.
type StepResult struct {
	StepID     string    `json:"step_id"`
	Kind       StepKind  `json:"kind"`
	Status     string    `json:"status"` // ok | awaiting_approval | failed
	Ref        string    `json:"ref,omitempty"`
	Output     any       `json:"output,omitempty"`
	Error      string    `json:"error,omitempty"`
	ExecutedAt time.Time `json:"executed_at"`
}

// Runner executes Profile A plans sequentially and fail-closed on approval gates.
type Runner struct {
	Records   RecordWriter
	Approvals ApprovalGate
	Notifier  OutboundNotifier
	Providers *ProviderRegistry
	Audit     AuditLogger
	Now       func() time.Time
}

func (r *Runner) now() time.Time {
	if r.Now != nil {
		return r.Now().UTC()
	}
	return time.Now().UTC()
}

func (r *Runner) audit(ctx context.Context, p Plan, action, outcome, detail string) {
	if r.Audit != nil {
		_ = r.Audit.Record(ctx, p.WorkspaceID, p.RunID, p.PrincipalID, action, outcome, detail)
	}
}

// Execute runs plan steps in order. It stops immediately on the first failed
// step or pending approval gate.
func (r *Runner) Execute(ctx context.Context, plan Plan) ([]StepResult, error) {
	if plan.RunID == "" || plan.WorkspaceID == "" {
		return nil, errors.New("opsrunner: run_id and workspace_id are required")
	}
	results := make([]StepResult, 0, len(plan.Steps))
	for _, step := range plan.Steps {
		res := StepResult{StepID: step.ID, Kind: step.Kind, ExecutedAt: r.now()}
		switch step.Kind {
		case StepRecordWrite:
			if r.Records == nil {
				res.Status, res.Error = "failed", "record writer not configured"
				results = append(results, res)
				r.audit(ctx, plan, "opsrunner.step.failed", "error", step.ID+": "+res.Error)
				return results, errors.New(res.Error)
			}
			recID, err := r.Records.WriteRecord(ctx, plan.WorkspaceID, step.Table, step.Payload)
			if err != nil {
				res.Status, res.Error = "failed", err.Error()
				results = append(results, res)
				r.audit(ctx, plan, "opsrunner.step.failed", "error", step.ID+": "+res.Error)
				return results, err
			}
			res.Status, res.Ref = "ok", recID
			results = append(results, res)
			r.audit(ctx, plan, "opsrunner.step.completed", "ok", step.ID+"="+recID)

		case StepApprovalGate:
			if r.Approvals == nil {
				res.Status, res.Error = "awaiting_approval", "approval gate not configured"
				results = append(results, res)
				r.audit(ctx, plan, "opsrunner.step.blocked_approval", "deny", step.ID)
				return results, ErrApprovalRequired
			}
			approved, aprID, err := r.Approvals.CheckApproval(ctx, plan.RunID, plan.WorkspaceID, step.ID, step.Message)
			if err != nil {
				res.Status, res.Error = "failed", err.Error()
				results = append(results, res)
				r.audit(ctx, plan, "opsrunner.step.failed", "error", step.ID+": "+res.Error)
				return results, err
			}
			if !approved {
				res.Status, res.Ref = "awaiting_approval", aprID
				results = append(results, res)
				r.audit(ctx, plan, "opsrunner.step.blocked_approval", "deny", step.ID+":"+aprID)
				return results, ErrApprovalRequired
			}
			res.Status, res.Ref = "ok", aprID
			results = append(results, res)
			r.audit(ctx, plan, "opsrunner.step.completed", "ok", step.ID+":"+aprID)

		case StepNotify:
			if r.Notifier == nil {
				res.Status, res.Error = "failed", "notifier not configured"
				results = append(results, res)
				r.audit(ctx, plan, "opsrunner.step.failed", "error", step.ID+": "+res.Error)
				return results, errors.New(res.Error)
			}
			if err := r.Notifier.SendNotification(ctx, plan.RunID, plan.WorkspaceID, step.Message); err != nil {
				res.Status, res.Error = "failed", err.Error()
				results = append(results, res)
				r.audit(ctx, plan, "opsrunner.step.failed", "error", step.ID+": "+res.Error)
				return results, err
			}
			res.Status = "ok"
			results = append(results, res)
			r.audit(ctx, plan, "opsrunner.step.completed", "ok", step.ID)

		case StepContextQuery:
			if r.Providers == nil {
				res.Status, res.Error = "failed", "context provider registry not configured"
				results = append(results, res)
				r.audit(ctx, plan, "opsrunner.step.failed", "error", step.ID+": "+res.Error)
				return results, errors.New(res.Error)
			}
			params := make(map[string]any, len(step.Payload)+1)
			for k, v := range step.Payload {
				params[k] = v
			}
			if step.Table != "" {
				if _, exists := params["table"]; !exists {
					params["table"] = step.Table
				}
			}
			ans, err := r.Providers.Query(ctx, step.Provider, QueryRequest{
				WorkspaceID: plan.WorkspaceID,
				PrincipalID: plan.PrincipalID,
				RunID:       plan.RunID,
				Question:    step.Question,
				Params:      params,
			})
			if err != nil {
				res.Status, res.Error = "failed", err.Error()
				results = append(results, res)
				r.audit(ctx, plan, "opsrunner.step.failed", "error", step.ID+": "+res.Error)
				return results, err
			}
			res.Status, res.Ref, res.Output = "ok", ans.ProviderID, ans
			results = append(results, res)
			r.audit(ctx, plan, "opsrunner.step.completed", "ok", step.ID+":"+ans.ProviderID)

		default:
			res.Status, res.Error = "failed", fmt.Sprintf("unsupported step kind %q", step.Kind)
			results = append(results, res)
			r.audit(ctx, plan, "opsrunner.step.failed", "error", step.ID+": "+res.Error)
			return results, errors.New(res.Error)
		}
	}
	return results, nil
}
