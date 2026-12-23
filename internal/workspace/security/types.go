// Package security implements F21 Workspace Security Scan (R34 / F21-D6).
//
// Scans always run with profile: readonly and never write to the worktree.
// Findings carry severity + file path, and remediation routes through
// workitem.Service.Create (Fix) or the audit ledger (Ignore / Reopen).
package security

import (
	"context"
	"errors"
	"time"

	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/factory/definition"
	"github.com/aegis/aegis/internal/factory/workitem"
	"github.com/aegis/aegis/internal/queue"
)

const ProfileReadonly = "readonly"

var (
	ErrNotFound          = errors.New("security_not_found")
	ErrForbidden         = errors.New("security.forbidden")
	ErrInvalidInput      = errors.New("security.invalid_input")
	ErrReasonRequired    = errors.New("reason_required")
	ErrReadonlyViolation = errors.New("security.readonly_violation")
)

// Scan mirrors 0023.workspace_security_scans.
type Scan struct {
	ID          string         `json:"id"`
	WorkspaceID string         `json:"workspace_id"`
	FactoryID   string         `json:"factory_id,omitempty"`
	RunID       string         `json:"run_id,omitempty"`
	Status      string         `json:"status"`
	Profile     string         `json:"profile"`
	Counts      map[string]int `json:"counts"`
	StartedBy   string         `json:"started_by"`
	CreatedAt   time.Time      `json:"created_at"`
	CompletedAt *time.Time     `json:"completed_at,omitempty"`
}

// Finding mirrors 0023.security_findings.
type Finding struct {
	ID             string    `json:"id"`
	ScanID         string    `json:"scan_id"`
	WorkspaceID    string    `json:"workspace_id"`
	Severity       string    `json:"severity"`
	RuleID         string    `json:"rule_id"`
	Title          string    `json:"title"`
	Description    string    `json:"description"`
	FilePath       string    `json:"file_path,omitempty"`
	LineNo         int       `json:"line_no,omitempty"`
	Status         string    `json:"status"`
	FixWorkItemID  string    `json:"fix_work_item_id,omitempty"`
	IgnoreReason   string    `json:"ignore_reason,omitempty"`
	UpdatedBy      string    `json:"updated_by,omitempty"`
	UpdatedAt      time.Time `json:"updated_at"`
}

// FindingInput is one raw finding emitted by a readonly scanner.
type FindingInput struct {
	Severity    string `json:"severity"`
	RuleID      string `json:"rule_id"`
	Title       string `json:"title"`
	Description string `json:"description"`
	FilePath    string `json:"file_path,omitempty"`
	LineNo      int    `json:"line_no,omitempty"`
}

func validSeverity(s string) bool {
	return s == "critical" || s == "high" || s == "medium" || s == "low"
}

// Store is implemented by MemoryStore and PostgresStore.
type Store interface {
	CreateScan(ctx context.Context, s Scan) error
	GetScan(ctx context.Context, workspaceID, id string) (Scan, error)
	UpdateScan(ctx context.Context, s Scan) error
	CreateFindings(ctx context.Context, findings []Finding) error
	GetFinding(ctx context.Context, workspaceID, id string) (Finding, error)
	ListFindings(ctx context.Context, workspaceID, scanID, status string) ([]Finding, error)
	UpdateFinding(ctx context.Context, f Finding) error
}

// WorkItemCreator is the F16 workitem.Service.Create + GetFactory seam.
type WorkItemCreator interface {
	GetFactory(ctx context.Context, factoryID string) (definition.Factory, error)
	Create(ctx context.Context, in workitem.CreateInput) (workitem.WorkItem, bool, error)
}

// AuditAppender is the subset of audit.Ledger used for remediation events.
type AuditAppender interface {
	Append(ctx context.Context, ev audit.Event) (int64, error)
}

// Config wires Service to existing subsystems.
type Config struct {
	Store      Store
	Enqueuer   queue.Enqueuer
	WorkItems  WorkItemCreator
	Ledger     AuditAppender
	Now        func() time.Time
}

// Service coordinates scan lifecycle and finding remediation.
type Service struct{ cfg Config }

func NewService(cfg Config) *Service {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &Service{cfg: cfg}
}

func (s *Service) clock() time.Time { return s.cfg.Now().UTC() }

func authorize(p auth.Principal, workspaceID string) error {
	if workspaceID == "" || !p.HasWorkspaceAccess(workspaceID) {
		return ErrNotFound
	}
	return nil
}
