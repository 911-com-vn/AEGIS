// Package automation - F19-Δ1/D19.11 and F19-Δ2/D19.12 deltas.
package automation

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"sync"

	"github.com/aegis/aegis/internal/factory/integration"
)

// TriggerDBChange is the db_change trigger kind (F19 §5.2, D19.11(d)).
const TriggerDBChange TriggerKind = "db_change"

// Automation lifecycle statuses introduced by the D19 deltas.
const (
	LastStatusUnpublished      = "unpublished"
	LastStatusPausedConnection = "paused_connection"
	LastStatusPublished        = "published"
)

var ErrAutomationNotFound = errors.New("automation_not_found")

// MaterializeInput is one automation row produced by an import/clone template
// (F15/F21). Source is "import" | "clone" | "template".
type MaterializeInput struct {
	ID          string
	FactoryID   string
	WorkspaceID string
	Name        string
	DisplayName string
	TriggerKind string
	TriggerSpec map[string]any
	Source      string
	CreatedBy   string
}

// UnpublishedMaterializeStore is the persistence seam for safe import/clone
// materialization and explicit publish / connection pause transitions. It is
// additive to the shipped F19 MaterializeStore (D19.4).
type UnpublishedMaterializeStore interface {
	CreateUnpublished(ctx context.Context, rows []FactoryAutomation) error
	Publish(ctx context.Context, id, principalID string) error
	PauseConnection(ctx context.Context, id string) error
}

// MaterializeUnpublished materializes imported/cloned automations ALWAYS with
// enabled=false and last_status='unpublished' until an admin explicitly calls
// Publish (D19.12). No fire path can reach these rows while unpublished.
func MaterializeUnpublished(ctx context.Context, store UnpublishedMaterializeStore, inputs []MaterializeInput) ([]FactoryAutomation, error) {
	if store == nil {
		return nil, errors.New("materialize store is nil")
	}
	rows := make([]FactoryAutomation, 0, len(inputs))
	for _, in := range inputs {
		if in.ID == "" {
			return nil, fmt.Errorf("materialize: empty automation id")
		}
		rows = append(rows, FactoryAutomation{
			ID:          in.ID,
			FactoryID:   in.FactoryID,
			WorkspaceID: in.WorkspaceID,
			Name:        in.Name,
			DisplayName: in.DisplayName,
			Enabled:     false,
			TriggerSpec: in.TriggerSpec,
			LastStatus:  LastStatusUnpublished,
		})
	}
	if err := store.CreateUnpublished(ctx, rows); err != nil {
		return nil, err
	}
	return rows, nil
}

// PublishAutomation flips an unpublished automation to enabled with an explicit
// audit-identifiable principal (D19.12).
func PublishAutomation(ctx context.Context, store UnpublishedMaterializeStore, id, principalID string) error {
	if store == nil || id == "" {
		return ErrAutomationNotFound
	}
	return store.Publish(ctx, id, principalID)
}

// PauseConnection marks an automation as paused due to missing/revoked
// connection credentials while keeping enabled=true so "Reconnect → Try again"
// works without editing git (D19.11(c)).
func PauseConnection(ctx context.Context, store UnpublishedMaterializeStore, id string) error {
	if store == nil || id == "" {
		return ErrAutomationNotFound
	}
	return store.PauseConnection(ctx, id)
}

// ConnectionLookup reports whether the workspace connection for an automation
// is present and active (F21 org_connections seam).
type ConnectionLookup interface {
	ConnectionActive(ctx context.Context, workspaceID, connectionID string) bool
}

// ConnectionChecker adapts a ConnectionLookup to integration.ConnectionChecker.
type ConnectionChecker struct {
	Lookup ConnectionLookup
}

var _ integration.ConnectionChecker = (*ConnectionChecker)(nil)

func (c *ConnectionChecker) ConnectionMissing(ctx context.Context, a integration.AutomationRow) bool {
	if c == nil || c.Lookup == nil {
		return false
	}
	connID := ""
	if v, ok := a.TriggerSpec["connection_id"].(string); ok {
		connID = v
	}
	if connID == "" {
		if v, ok := a.TargetOverrides["connection_id"].(string); ok {
			connID = v
		}
	}
	if connID == "" {
		return false
	}
	return !c.Lookup.ConnectionActive(ctx, a.WorkspaceID, connID)
}

// MemoryMaterializeStore is the deterministic in-memory D19.12 store.
type MemoryMaterializeStore struct {
	mu   sync.Mutex
	rows map[string]FactoryAutomation
}

func NewMemoryMaterializeStore() *MemoryMaterializeStore {
	return &MemoryMaterializeStore{rows: map[string]FactoryAutomation{}}
}

func (s *MemoryMaterializeStore) CreateUnpublished(_ context.Context, rows []FactoryAutomation) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.rows == nil {
		s.rows = map[string]FactoryAutomation{}
	}
	for _, r := range rows {
		// Fail closed: never allow an import/clone to arrive enabled.
		r.Enabled = false
		r.LastStatus = LastStatusUnpublished
		r.PausedConnection = false
		s.rows[r.ID] = r
	}
	return nil
}

func (s *MemoryMaterializeStore) Publish(_ context.Context, id, _ string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.rows[id]
	if !ok {
		return ErrAutomationNotFound
	}
	r.Enabled = true
	r.LastStatus = LastStatusPublished
	r.PausedConnection = false
	s.rows[id] = r
	return nil
}

func (s *MemoryMaterializeStore) PauseConnection(_ context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.rows[id]
	if !ok {
		return ErrAutomationNotFound
	}
	r.Enabled = true // keep definition enabled for Reconnect -> Try again
	r.PausedConnection = true
	r.LastStatus = LastStatusPausedConnection
	s.rows[id] = r
	return nil
}

func (s *MemoryMaterializeStore) List() []FactoryAutomation {
	s.mu.Lock()
	defer s.mu.Unlock()
	ids := make([]string, 0, len(s.rows))
	for id := range s.rows {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	out := make([]FactoryAutomation, 0, len(ids))
	for _, id := range ids {
		out = append(out, s.rows[id])
	}
	return out
}

func (s *MemoryMaterializeStore) Get(id string) (FactoryAutomation, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.rows[id]
	return r, ok
}

var _ UnpublishedMaterializeStore = (*MemoryMaterializeStore)(nil)
