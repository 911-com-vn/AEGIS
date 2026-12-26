package identity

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
	// ErrPrincipalNotFound is returned when a principal does not exist.
	ErrPrincipalNotFound = errors.New("identity: principal not found")
	// ErrInvalidPrincipalID is returned when an ID violates ^(usr|agt)_[a-z0-9_]+$.
	ErrInvalidPrincipalID = errors.New("identity: invalid principal id (must match ^(usr|agt)_[a-z0-9_]+$)")
	rePrincipalID         = regexp.MustCompile(`^(usr|agt)_[a-z0-9_]+$`)
)

// PrincipalRecord represents a managed human or agent principal.
type PrincipalRecord struct {
	ID              string     `json:"id"`
	Kind            string     `json:"kind"` // human | agent
	DisplayName     string     `json:"display_name"`
	Email           string     `json:"email,omitempty"`
	DeptID          string     `json:"dept_id,omitempty"`
	Workspaces      []string   `json:"workspaces"`
	Flags           []string   `json:"flags"`
	Suspended       bool       `json:"suspended"`
	SuspendedReason string     `json:"suspended_reason,omitempty"`
	SuspendedBy     string     `json:"suspended_by,omitempty"`
	SuspendedAt     *time.Time `json:"suspended_at,omitempty"`
	CreatedAt       time.Time  `json:"created_at"`
	UpdatedAt       time.Time  `json:"updated_at"`
}

func clonePrincipal(r PrincipalRecord) PrincipalRecord {
	r.Workspaces = append([]string{}, r.Workspaces...)
	if r.Workspaces == nil {
		r.Workspaces = []string{}
	}
	r.Flags = append([]string{}, r.Flags...)
	if r.Flags == nil {
		r.Flags = []string{}
	}
	if r.SuspendedAt != nil {
		t := *r.SuspendedAt
		r.SuspendedAt = &t
	}
	return r
}

// ValidatePrincipalID verifies the principal ID format and kind consistency.
func ValidatePrincipalID(id, kind string) error {
	id = strings.TrimSpace(id)
	if !rePrincipalID.MatchString(id) {
		return ErrInvalidPrincipalID
	}
	if kind != "human" && kind != "agent" {
		return errors.New("identity: kind must be 'human' or 'agent'")
	}
	if kind == "human" && !strings.HasPrefix(id, "usr_") {
		return errors.New("identity: human principal id must start with 'usr_'")
	}
	if kind == "agent" && !strings.HasPrefix(id, "agt_") {
		return errors.New("identity: agent principal id must start with 'agt_'")
	}
	return nil
}

// PrincipalStore persists managed principals and suspension state.
type PrincipalStore interface {
	List(ctx context.Context) ([]PrincipalRecord, error)
	Get(ctx context.Context, id string) (PrincipalRecord, error)
	Upsert(ctx context.Context, rec PrincipalRecord) (PrincipalRecord, error)
	SetSuspended(ctx context.Context, id string, suspended bool, reason, actorID string) (PrincipalRecord, error)
	GrantFlag(ctx context.Context, id, flag string) (PrincipalRecord, error)
	RevokeFlag(ctx context.Context, id, flag string) (PrincipalRecord, error)
	ListSuspendedIDs(ctx context.Context) ([]string, error)
}

// MemoryPrincipalStore is the in-memory fallback when AEGIS_PG_DSN is unset.
type MemoryPrincipalStore struct {
	mu    sync.RWMutex
	items map[string]PrincipalRecord
}

func NewMemoryPrincipalStore() *MemoryPrincipalStore {
	return &MemoryPrincipalStore{items: map[string]PrincipalRecord{}}
}

func (s *MemoryPrincipalStore) List(_ context.Context) ([]PrincipalRecord, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]PrincipalRecord, 0, len(s.items))
	for _, r := range s.items {
		out = append(out, clonePrincipal(r))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

func (s *MemoryPrincipalStore) Get(_ context.Context, id string) (PrincipalRecord, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	r, ok := s.items[id]
	if !ok {
		return PrincipalRecord{}, ErrPrincipalNotFound
	}
	return clonePrincipal(r), nil
}

func (s *MemoryPrincipalStore) Upsert(_ context.Context, rec PrincipalRecord) (PrincipalRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now().UTC()
	existing, exists := s.items[rec.ID]
	if exists {
		rec.CreatedAt = existing.CreatedAt
		if rec.Suspended == false && existing.Suspended {
			// Preserve existing suspension state on implicit Upsert (ensureCaller).
			rec.Suspended = existing.Suspended
			rec.SuspendedReason = existing.SuspendedReason
			rec.SuspendedBy = existing.SuspendedBy
			rec.SuspendedAt = existing.SuspendedAt
		}
	} else if rec.CreatedAt.IsZero() {
		rec.CreatedAt = now
	}
	rec.UpdatedAt = now
	if rec.Kind == "" {
		if strings.HasPrefix(rec.ID, "agt_") {
			rec.Kind = "agent"
		} else {
			rec.Kind = "human"
		}
	}
	if rec.Workspaces == nil {
		rec.Workspaces = []string{}
	}
	if rec.Flags == nil {
		rec.Flags = []string{}
	}
	rec = clonePrincipal(rec)
	s.items[rec.ID] = rec
	return clonePrincipal(rec), nil
}

func (s *MemoryPrincipalStore) SetSuspended(_ context.Context, id string, suspended bool, reason, actorID string) (PrincipalRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now().UTC()
	rec, ok := s.items[id]
	if !ok {
		kind := "agent"
		if strings.HasPrefix(id, "usr_") {
			kind = "human"
		}
		rec = PrincipalRecord{
			ID:          id,
			Kind:        kind,
			DisplayName: id,
			Workspaces:  []string{},
			Flags:       []string{},
			CreatedAt:   now,
		}
	}
	rec.Suspended = suspended
	if suspended {
		rec.SuspendedReason = strings.TrimSpace(reason)
		rec.SuspendedBy = actorID
		rec.SuspendedAt = &now
	} else {
		rec.SuspendedReason = ""
		rec.SuspendedBy = actorID
		rec.SuspendedAt = nil
	}
	rec.UpdatedAt = now
	s.items[id] = clonePrincipal(rec)
	return clonePrincipal(rec), nil
}

func (s *MemoryPrincipalStore) GrantFlag(_ context.Context, id, flag string) (PrincipalRecord, error) {
	flag = strings.TrimSpace(flag)
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now().UTC()
	rec, ok := s.items[id]
	if !ok {
		kind := "agent"
		if strings.HasPrefix(id, "usr_") {
			kind = "human"
		}
		rec = PrincipalRecord{
			ID:          id,
			Kind:        kind,
			DisplayName: id,
			Workspaces:  []string{},
			Flags:       []string{},
			CreatedAt:   now,
		}
	}
	found := false
	for _, f := range rec.Flags {
		if f == flag {
			found = true
			break
		}
	}
	if !found && flag != "" {
		rec.Flags = append(rec.Flags, flag)
	}
	rec.UpdatedAt = now
	s.items[id] = clonePrincipal(rec)
	return clonePrincipal(rec), nil
}

func (s *MemoryPrincipalStore) RevokeFlag(_ context.Context, id, flag string) (PrincipalRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.items[id]
	if !ok {
		return PrincipalRecord{}, ErrPrincipalNotFound
	}
	next := make([]string, 0, len(rec.Flags))
	for _, f := range rec.Flags {
		if f != flag {
			next = append(next, f)
		}
	}
	rec.Flags = next
	rec.UpdatedAt = time.Now().UTC()
	s.items[id] = clonePrincipal(rec)
	return clonePrincipal(rec), nil
}

func (s *MemoryPrincipalStore) ListSuspendedIDs(_ context.Context) ([]string, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []string
	for id, r := range s.items {
		if r.Suspended {
			out = append(out, id)
		}
	}
	sort.Strings(out)
	return out, nil
}
