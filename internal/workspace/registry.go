package workspace

import (
	"context"
	"errors"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

var (
	// ErrNotFound is returned when a workspace does not exist.
	ErrNotFound = errors.New("workspace: not found")
	// ErrAlreadyExists is returned when creating a duplicate workspace_id.
	ErrAlreadyExists = errors.New("workspace: already exists")
	// ErrInvalidID is returned when a new workspace ID does not match ^ws_[a-z0-9_]+$.
	ErrInvalidID = errors.New("workspace: invalid id (must match ^ws_[a-z0-9_]+$)")
	// ErrInvalidLLMMode is returned when llm_mode is not sovereign|hybrid|cloud.
	ErrInvalidLLMMode = errors.New("workspace: invalid llm_mode (must be sovereign, hybrid, or cloud)")

	reWorkspaceID = regexp.MustCompile(`^ws_[a-z0-9_]+$`)
)

// LLMMode values per AEGIS_PLATFORM_ARCHITECTURE.md §0.5.
const (
	LLMModeSovereign = "sovereign"
	LLMModeHybrid    = "hybrid"
	LLMModeCloud     = "cloud"
)

// Record represents a managed AEGIS workspace.
type Record struct {
	ID           string    `json:"id"`
	DisplayName  string    `json:"display_name"`
	DataSourceID string    `json:"datasource_id"`
	LLMMode      string    `json:"llm_mode"`
	Description  string    `json:"description,omitempty"`
	Archived     bool      `json:"archived"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

// Patch holds optional fields for PATCH /api/v1/workspaces/:id.
type Patch struct {
	DisplayName  *string `json:"display_name,omitempty"`
	DataSourceID *string `json:"datasource_id,omitempty"`
	LLMMode      *string `json:"llm_mode,omitempty"`
	Description  *string `json:"description,omitempty"`
}

// ValidateWorkspaceID enforces ^ws_[a-z0-9_]+$ (matching capability.Claims.Validate).
func ValidateWorkspaceID(id string) error {
	if !reWorkspaceID.MatchString(strings.TrimSpace(id)) {
		return ErrInvalidID
	}
	return nil
}

// ValidateLLMMode ensures mode is one of sovereign|hybrid|cloud.
func ValidateLLMMode(mode string) error {
	switch strings.TrimSpace(mode) {
	case LLMModeSovereign, LLMModeHybrid, LLMModeCloud:
		return nil
	default:
		return ErrInvalidLLMMode
	}
}

// Store persists managed workspaces.
type Store interface {
	List(ctx context.Context) ([]Record, error)
	Get(ctx context.Context, id string) (Record, error)
	Ensure(ctx context.Context, rec Record) error
	Create(ctx context.Context, rec Record) (Record, error)
	Update(ctx context.Context, id string, patch Patch) (Record, error)
	SetArchived(ctx context.Context, id string, archived bool) (Record, error)
}

// MemoryStore is the thread-safe fallback when AEGIS_PG_DSN is unset.
type MemoryStore struct {
	mu    sync.RWMutex
	items map[string]Record
}

func NewMemoryStore() *MemoryStore {
	return &MemoryStore{items: map[string]Record{}}
}

func (s *MemoryStore) List(_ context.Context) ([]Record, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Record, 0, len(s.items))
	for _, r := range s.items {
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

func (s *MemoryStore) Get(_ context.Context, id string) (Record, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	r, ok := s.items[id]
	if !ok {
		return Record{}, ErrNotFound
	}
	return r, nil
}

func (s *MemoryStore) Ensure(_ context.Context, rec Record) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.items[rec.ID]; ok {
		return nil
	}
	now := time.Now().UTC()
	if rec.DataSourceID == "" {
		rec.DataSourceID = "pg-main"
	}
	if rec.LLMMode == "" {
		rec.LLMMode = LLMModeHybrid
	}
	if rec.DisplayName == "" {
		rec.DisplayName = rec.ID
	}
	rec.CreatedAt = now
	rec.UpdatedAt = now
	s.items[rec.ID] = rec
	return nil
}

func (s *MemoryStore) Create(_ context.Context, rec Record) (Record, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.items[rec.ID]; ok {
		return Record{}, ErrAlreadyExists
	}
	now := time.Now().UTC()
	if rec.DataSourceID == "" {
		rec.DataSourceID = "pg-main"
	}
	if rec.LLMMode == "" {
		rec.LLMMode = LLMModeHybrid
	}
	rec.CreatedAt = now
	rec.UpdatedAt = now
	s.items[rec.ID] = rec
	return rec, nil
}

func (s *MemoryStore) Update(_ context.Context, id string, patch Patch) (Record, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.items[id]
	if !ok {
		return Record{}, ErrNotFound
	}
	if patch.DisplayName != nil {
		rec.DisplayName = strings.TrimSpace(*patch.DisplayName)
	}
	if patch.DataSourceID != nil && strings.TrimSpace(*patch.DataSourceID) != "" {
		rec.DataSourceID = strings.TrimSpace(*patch.DataSourceID)
	}
	if patch.LLMMode != nil {
		mode := strings.TrimSpace(*patch.LLMMode)
		if err := ValidateLLMMode(mode); err != nil {
			return Record{}, err
		}
		rec.LLMMode = mode
	}
	if patch.Description != nil {
		rec.Description = strings.TrimSpace(*patch.Description)
	}
	rec.UpdatedAt = time.Now().UTC()
	s.items[id] = rec
	return rec, nil
}

func (s *MemoryStore) SetArchived(_ context.Context, id string, archived bool) (Record, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.items[id]
	if !ok {
		return Record{}, ErrNotFound
	}
	rec.Archived = archived
	rec.UpdatedAt = time.Now().UTC()
	s.items[id] = rec
	return rec, nil
}
