package security

import (
	"context"
	"strings"

	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/factory/workitem"
	"github.com/aegis/aegis/internal/queue"
	"github.com/aegis/aegis/internal/redact"
	"github.com/aegis/aegis/internal/workspace"
)

// StartScan creates a queued readonly scan and dispatches one worker task via
// the single existing queue.Enqueue path (F21-D2 / R34).
func (s *Service) StartScan(ctx context.Context, p auth.Principal, workspaceID, factoryID string) (Scan, error) {
	if err := authorize(p, workspaceID); err != nil {
		return Scan{}, err
	}
	id, err := workspace.NewID("sscan_")
	if err != nil {
		return Scan{}, err
	}
	sc := Scan{
		ID: id, WorkspaceID: workspaceID, FactoryID: factoryID,
		RunID: "run_" + id, Status: "queued", Profile: ProfileReadonly,
		Counts: map[string]int{"critical": 0, "high": 0, "medium": 0, "low": 0, "ignored": 0},
		StartedBy: p.ID, CreatedAt: s.clock(),
	}
	if err := s.cfg.Store.CreateScan(ctx, sc); err != nil {
		return Scan{}, err
	}
	if s.cfg.Enqueuer != nil {
		_, err := s.cfg.Enqueuer.Enqueue(ctx, queue.DispatchTask{
			WorkspaceID: workspaceID, PrincipalID: p.ID,
			TaskID: "tsk_ws_scan:" + sc.ID, RunID: sc.RunID,
			Lane: "fast", Profile: ProfileReadonly,
			Context: map[string]any{
				"task_kind": "workspace:security_scan", "scan_id": sc.ID, "workspace_id": workspaceID,
			},
		})
		if err != nil {
			sc.Status = "failed"
			_ = s.cfg.Store.UpdateScan(ctx, sc)
			return Scan{}, err
		}
	}
	return sc, nil
}

// CompleteScan persists validated findings from a readonly worker (or directly
// supplied findings) and updates severity counts.
func (s *Service) CompleteScan(ctx context.Context, workspaceID, scanID string, inputs []FindingInput) (Scan, error) {
	sc, err := s.cfg.Store.GetScan(ctx, workspaceID, scanID)
	if err != nil {
		return Scan{}, ErrNotFound
	}
	if sc.Profile != ProfileReadonly {
		return Scan{}, ErrReadonlyViolation
	}
	if sc.Status == "completed" {
		return Scan{}, ErrInvalidInput
	}
	findings := make([]Finding, 0, len(inputs))
	counts := map[string]int{"critical": 0, "high": 0, "medium": 0, "low": 0, "ignored": 0}
	now := s.clock()
	for _, in := range inputs {
		if !validSeverity(in.Severity) || in.RuleID == "" || in.Title == "" || in.Description == "" {
			return Scan{}, ErrInvalidInput
		}
		id, err := workspace.NewID("sfind_")
		if err != nil {
			return Scan{}, err
		}
		findings = append(findings, Finding{
			ID: id, ScanID: sc.ID, WorkspaceID: workspaceID,
			Severity: in.Severity, RuleID: in.RuleID, Title: in.Title,
			Description: in.Description, FilePath: in.FilePath, LineNo: in.LineNo,
			Status: "open", UpdatedAt: now,
		})
		counts[in.Severity]++
	}
	if err := s.cfg.Store.CreateFindings(ctx, findings); err != nil {
		return Scan{}, err
	}
	sc.Status = "completed"
	sc.Counts = counts
	t := now
	sc.CompletedAt = &t
	if err := s.cfg.Store.UpdateScan(ctx, sc); err != nil {
		return Scan{}, err
	}
	return sc, nil
}

// ExecuteScan runs a ReadonlyScanner over in-memory files and completes the
// scan. No file or worktree write occurs on this path.
func (s *Service) ExecuteScan(ctx context.Context, workspaceID, scanID string, files map[string]string) (Scan, error) {
	sc, err := s.cfg.Store.GetScan(ctx, workspaceID, scanID)
	if err != nil {
		return Scan{}, ErrNotFound
	}
	if sc.Profile != ProfileReadonly {
		return Scan{}, ErrReadonlyViolation
	}
	scanner, err := NewReadonlyScanner(DefaultRules)
	if err != nil {
		return Scan{}, err
	}
	inputs, err := scanner.Scan(ctx, workspaceID, files)
	if err != nil {
		return Scan{}, err
	}
	return s.CompleteScan(ctx, workspaceID, scanID, inputs)
}

// Fix creates a new work item via workitem.Service.Create and links it to the
// finding (fix_work_item_id), moving status to fixing.
func (s *Service) Fix(ctx context.Context, p auth.Principal, workspaceID, findingID, factoryID string) (Finding, workitem.WorkItem, error) {
	if err := authorize(p, workspaceID); err != nil {
		return Finding{}, workitem.WorkItem{}, err
	}
	if s.cfg.WorkItems == nil || factoryID == "" {
		return Finding{}, workitem.WorkItem{}, ErrInvalidInput
	}
	f, err := s.cfg.Store.GetFinding(ctx, workspaceID, findingID)
	if err != nil {
		return Finding{}, workitem.WorkItem{}, ErrNotFound
	}
	fac, err := s.cfg.WorkItems.GetFactory(ctx, factoryID)
	if err != nil || fac.WorkspaceID != workspaceID {
		return Finding{}, workitem.WorkItem{}, ErrForbidden
	}
	wi, _, err := s.cfg.WorkItems.Create(ctx, workitem.CreateInput{
		FactoryID: factoryID, WorkspaceID: workspaceID, Source: "api",
		Title: "Fix security finding " + f.RuleID,
		Body: f.Title + ": " + f.Description + " (" + f.FilePath + ")",
		SourceRef: map[string]any{
			"finding_id": f.ID, "scan_id": f.ScanID, "rule_id": f.RuleID, "severity": f.Severity,
		},
		BudgetUSD: 1.0, CreatedBy: p.ID,
	})
	if err != nil {
		return Finding{}, workitem.WorkItem{}, err
	}
	f.Status = "fixing"
	f.FixWorkItemID = wi.ID
	f.UpdatedBy = p.ID
	f.UpdatedAt = s.clock()
	if err := s.cfg.Store.UpdateFinding(ctx, f); err != nil {
		return Finding{}, workitem.WorkItem{}, err
	}
	s.appendAudit(ctx, p, workspaceID, f.ID, "security.finding.fixed", "fix_work_item_id="+wi.ID)
	return f, wi, nil
}

// Ignore requires a non-empty reason and writes audit security.finding.ignored.
func (s *Service) Ignore(ctx context.Context, p auth.Principal, workspaceID, findingID, reason string) (Finding, error) {
	if err := authorize(p, workspaceID); err != nil {
		return Finding{}, err
	}
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return Finding{}, ErrReasonRequired
	}
	f, err := s.cfg.Store.GetFinding(ctx, workspaceID, findingID)
	if err != nil {
		return Finding{}, ErrNotFound
	}
	f.Status = "ignored"
	f.IgnoreReason = reason
	f.UpdatedBy = p.ID
	f.UpdatedAt = s.clock()
	if err := s.cfg.Store.UpdateFinding(ctx, f); err != nil {
		return Finding{}, err
	}
	s.appendAudit(ctx, p, workspaceID, f.ID, "security.finding.ignored", "reason="+reason)
	return f, nil
}

// Reopen moves an ignored/fixing finding back to open with an audit record.
func (s *Service) Reopen(ctx context.Context, p auth.Principal, workspaceID, findingID string) (Finding, error) {
	if err := authorize(p, workspaceID); err != nil {
		return Finding{}, err
	}
	f, err := s.cfg.Store.GetFinding(ctx, workspaceID, findingID)
	if err != nil {
		return Finding{}, ErrNotFound
	}
	f.Status = "open"
	f.IgnoreReason = ""
	f.UpdatedBy = p.ID
	f.UpdatedAt = s.clock()
	if err := s.cfg.Store.UpdateFinding(ctx, f); err != nil {
		return Finding{}, err
	}
	s.appendAudit(ctx, p, workspaceID, f.ID, "security.finding.reopened", "")
	return f, nil
}

func (s *Service) appendAudit(ctx context.Context, p auth.Principal, workspaceID, findingID, action, command string) {
	if s.cfg.Ledger == nil {
		return
	}
	if command != "" {
		command, _ = redact.Redact(command)
	}
	_, _ = s.cfg.Ledger.Append(ctx, audit.Event{
		OccurredAt: s.clock(), WorkspaceID: workspaceID,
		TaskID: "sfind:" + findingID, PrincipalID: p.ID,
		Action: action, Outcome: "ok", Command: command,
	})
}
