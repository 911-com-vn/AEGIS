package workitem

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
)

const (
	OriginKindUser           = "user"
	OriginKindAutomation     = "automation"
	OriginKindWatchdogReview = "watchdog_review"
)

var (
	ErrWatchdogNotFound    = errors.New("watchdog_not_found")
	ErrWatchdogScopeDenied = errors.New("watchdog_scope_denied")
)

// WatchdogConfig is the durable per-work-item watchdog configuration (0045).
type WatchdogConfig struct {
	ID                      string     `json:"id"`
	WorkspaceID             string     `json:"workspace_id"`
	FactoryID               string     `json:"factory_id"`
	WorkItemID              string     `json:"work_item_id"`
	WatchdogWorker          string     `json:"watchdog_worker"`
	Instructions            string     `json:"instructions,omitempty"`
	Enabled                 bool       `json:"enabled"`
	LastReviewedFingerprint string     `json:"last_reviewed_fingerprint,omitempty"`
	LastReviewRunID         string     `json:"last_review_run_id,omitempty"`
	LastReviewedAt          *time.Time `json:"last_reviewed_at,omitempty"`
	CreatedBy               string     `json:"created_by"`
	CreatedAt               time.Time  `json:"created_at"`
	UpdatedAt               time.Time  `json:"updated_at"`
	DisabledAt              *time.Time `json:"disabled_at,omitempty"`
}

// WatchdogStore persists per-work-item watchdog configurations.
type WatchdogStore interface {
	GetWatchdog(ctx context.Context, workItemID string) (WatchdogConfig, error)
	UpsertWatchdog(ctx context.Context, cfg WatchdogConfig) (WatchdogConfig, error)
	DisableWatchdog(ctx context.Context, workItemID string, now time.Time) error
	MarkWatchdogReviewed(ctx context.Context, workItemID, fingerprint, runID string, now time.Time) error
	ListActiveWatchdogs(ctx context.Context, limit int) ([]WatchdogConfig, error)
}

// WatchdogEvaluation is the deterministic outcome of scanning a watched work item.
type WatchdogEvaluation struct {
	ShouldTrigger bool   `json:"should_trigger"`
	Reason        string `json:"reason"`
	Fingerprint   string `json:"fingerprint,omitempty"`
}

// ComputeStopFingerprint returns a deterministic SHA-256 fingerprint over the
// stopped work item's state, its stage runs, open approval IDs, and the active
// watchdog configuration (worker + instructions). Updating watchdog worker or
// instructions changes the fingerprint and triggers a fresh review pass.
func ComputeStopFingerprint(
	wi WorkItem,
	runs []StageRun,
	openApprovalIDs []string,
	cfg WatchdogConfig,
) string {
	h := sha256.New()
	write := func(k, v string) {
		_, _ = fmt.Fprintf(h, "%s=%s\n", k, v)
	}
	write("wi", wi.ID)
	write("state", string(wi.State))
	write("stage", wi.CurrentStage)
	write("worker", strings.TrimSpace(cfg.WatchdogWorker))
	write("instructions", strings.TrimSpace(cfg.Instructions))

	sortedRuns := append([]StageRun(nil), runs...)
	sort.Slice(sortedRuns, func(i, j int) bool {
		if sortedRuns[i].Stage != sortedRuns[j].Stage {
			return sortedRuns[i].Stage < sortedRuns[j].Stage
		}
		if sortedRuns[i].Attempt != sortedRuns[j].Attempt {
			return sortedRuns[i].Attempt < sortedRuns[j].Attempt
		}
		return sortedRuns[i].ID < sortedRuns[j].ID
	})
	for _, r := range sortedRuns {
		write("run", fmt.Sprintf("%s:%s:%d:%s", r.ID, r.Stage, r.Attempt, r.State))
	}

	sortedApprovals := append([]string(nil), openApprovalIDs...)
	sort.Strings(sortedApprovals)
	for _, id := range sortedApprovals {
		write("approval", strings.TrimSpace(id))
	}

	return hex.EncodeToString(h.Sum(nil))
}

// isStoppedState reports whether a work item has come to rest and is eligible
// for watchdog verification.
func isStoppedState(st string) bool {
	switch st {
	case StateDone, StateCancelled, StateFailed, StateBlocked, StateAwaitingHuman, StateAwaitingGate:
		return true
	default:
		return false
	}
}

// EvaluateWatchdog decides whether a watched work item should wake its watchdog
// worker. Guarantees:
//   - Disabled watchdogs never trigger.
//   - Watchdog's own review items (`originKind == watchdog_review`) never trigger.
//   - Live work items or items with any active stage run never trigger.
//   - Identical `last_reviewed_fingerprint` suppresses duplicate wakes.
func EvaluateWatchdog(
	wi WorkItem,
	originKind string,
	runs []StageRun,
	openApprovalIDs []string,
	cfg WatchdogConfig,
) WatchdogEvaluation {
	if !cfg.Enabled {
		return WatchdogEvaluation{ShouldTrigger: false, Reason: "watchdog_disabled"}
	}
	if strings.TrimSpace(originKind) == OriginKindWatchdogReview {
		return WatchdogEvaluation{ShouldTrigger: false, Reason: "self_origin_excluded"}
	}
	if !isStoppedState(wi.State) {
		return WatchdogEvaluation{ShouldTrigger: false, Reason: "work_item_live"}
	}
	for _, r := range runs {
		st := strings.ToLower(strings.TrimSpace(r.State))
		if st == "queued" || st == "running" || st == "dispatched" {
			return WatchdogEvaluation{ShouldTrigger: false, Reason: "active_stage_run"}
		}
	}

	fp := ComputeStopFingerprint(wi, runs, openApprovalIDs, cfg)
	if fp == cfg.LastReviewedFingerprint {
		return WatchdogEvaluation{ShouldTrigger: false, Reason: "fingerprint_already_reviewed", Fingerprint: fp}
	}
	return WatchdogEvaluation{ShouldTrigger: true, Reason: "new_stopped_state", Fingerprint: fp}
}

// WatchdogScope is carried by watchdog review runs for server-side enforcement.
type WatchdogScope struct {
	WatchdogID  string `json:"watchdog_id"`
	WorkspaceID string `json:"workspace_id"`
	WorkItemID  string `json:"work_item_id"`
}

// WatchdogAction classifies mutations a watchdog run may attempt.
type WatchdogAction string

const (
	WatchdogActionReadWorkItem     WatchdogAction = "read_work_item"
	WatchdogActionCommentFollowup  WatchdogAction = "comment_followup"
	WatchdogActionReopenStage      WatchdogAction = "reopen_stage"
	WatchdogActionApproveGate      WatchdogAction = "approve_gate"
	WatchdogActionMutateFactory    WatchdogAction = "mutate_factory"
	WatchdogActionMutateWatchdog   WatchdogAction = "mutate_watchdog"
)

// CheckWatchdogScopeMutation enforces the R17/Paperclip authority contract on
// every watchdog-originated action. Custom instructions can NEVER widen these
// server-side boundaries.
func CheckWatchdogScopeMutation(scope WatchdogScope, targetWorkspaceID, targetWorkItemID string, action WatchdogAction) error {
	if scope.WorkspaceID == "" || scope.WorkItemID == "" {
		return fmt.Errorf("%w: incomplete watchdog scope", ErrWatchdogScopeDenied)
	}
	if targetWorkspaceID != scope.WorkspaceID {
		return fmt.Errorf("%w: cross-workspace access denied", ErrWatchdogScopeDenied)
	}
	if targetWorkItemID != "" && targetWorkItemID != scope.WorkItemID {
		return fmt.Errorf("%w: mutation outside watched work item denied", ErrWatchdogScopeDenied)
	}
	switch action {
	case WatchdogActionReadWorkItem, WatchdogActionCommentFollowup, WatchdogActionReopenStage:
		return nil
	case WatchdogActionApproveGate, WatchdogActionMutateFactory, WatchdogActionMutateWatchdog:
		return fmt.Errorf("%w: action %s forbidden for watchdog runs (R17)", ErrWatchdogScopeDenied, action)
	default:
		return fmt.Errorf("%w: unknown action %s", ErrWatchdogScopeDenied, action)
	}
}
