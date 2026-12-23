// Package backups implements F21 Named DB Snapshots, Safety Backup before
// Restore and Safe Workspace Clone (F21-D9, R36).
package backups

import (
	"context"
	"errors"
	"time"

	"github.com/aegis/aegis/internal/workspace/data"
)

const (
	KindManual         = "manual"
	KindPreAgentBulk   = "pre_agent_bulk"
	KindPreRestoreSafe = "pre_restore_safety"
)

var (
	ErrNotFound      = errors.New("backup_not_found")
	ErrInvalidInput  = errors.New("backup.invalid_input")
	ErrForbidden     = errors.New("backup.forbidden")
	ErrTargetNotEmpty = errors.New("backup.target_not_empty")
)

// Snapshot mirrors 0023.ws_db_snapshots.
type Snapshot struct {
	ID          string    `json:"id"`
	WorkspaceID string    `json:"workspace_id"`
	Name        string    `json:"name"`
	Kind        string    `json:"kind"`
	TableCount  int       `json:"table_count"`
	RecordCount int       `json:"record_count"`
	StorageKey  string    `json:"storage_key"`
	CreatedBy   string    `json:"created_by"`
	CreatedAt   time.Time `json:"created_at"`
}

// RestoreResult describes a preview or an applied restore.
type RestoreResult struct {
	Preview          bool     `json:"preview"`
	SnapshotID       string   `json:"snapshot_id"`
	TableCount       int      `json:"table_count"`
	RecordCount      int      `json:"record_count"`
	Tables           []string `json:"tables"`
	SafetySnapshotID string   `json:"safety_snapshot_id,omitempty"`
}

// CloneOptions separates record and history copying (spec §4 / F21-D9).
type CloneOptions struct {
	CopyRecords bool `json:"copy_records"`
	CopyHistory bool `json:"copy_history"`
}

// CloneResult reports what was cloned plus automation IDs forced unpublished.
type CloneResult struct {
	SourceWorkspaceID     string   `json:"source_workspace_id"`
	TargetWorkspaceID     string   `json:"target_workspace_id"`
	TableCount            int      `json:"table_count"`
	RecordCount           int      `json:"record_count"`
	AutomationCount       int      `json:"automation_count"`
	UnpublishedAutomation []string `json:"unpublished_automation_ids"`
}

// AutomationRecord is the minimal automation projection for safe cloning.
type AutomationRecord struct {
	ID          string `json:"id"`
	WorkspaceID string `json:"workspace_id"`
	Name        string `json:"name"`
	Enabled     bool   `json:"enabled"`
}

// UnpublishedClone forces every cloned automation to enabled=false (R36).
func UnpublishedClone(src AutomationRecord, targetWorkspaceID string) AutomationRecord {
	return AutomationRecord{
		ID: src.ID, WorkspaceID: targetWorkspaceID, Name: src.Name, Enabled: false,
	}
}

// AutomationSource lists and writes cloned automations (F19 seam).
type AutomationSource interface {
	ListByWorkspace(ctx context.Context, workspaceID string) ([]AutomationRecord, error)
	CloneRecords(ctx context.Context, records []AutomationRecord) error
}

// DataStore is the subset of internal/workspace/data.Store used by backups.
type DataStore interface {
	LoadWorkspace(ctx context.Context, workspaceID string) (data.WorkspaceData, error)
	ReplaceWorkspace(ctx context.Context, workspaceID string, d data.WorkspaceData) error
	ReplaceOutbox(ctx context.Context, workspaceID string, rows []data.OutboxRow) error
}

// BlobStore stores snapshot payloads (JSONL / zstd in production).
type BlobStore interface {
	Put(ctx context.Context, key string, payload []byte) error
	Get(ctx context.Context, key string) ([]byte, error)
}

// SnapshotStore persists snapshot metadata (0023.ws_db_snapshots).
type SnapshotStore interface {
	Create(ctx context.Context, s Snapshot) error
	Get(ctx context.Context, workspaceID, id string) (Snapshot, error)
	List(ctx context.Context, workspaceID string) ([]Snapshot, error)
}
