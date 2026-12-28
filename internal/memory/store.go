package memory

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/aegis/aegis/internal/knowledge"
)

// Store persists Factory & Agent memory entries and provider bindings.
type Store interface {
	ListEntries(ctx context.Context, f ListFilter) ([]MemoryEntry, error)
	CreateEntry(ctx context.Context, e MemoryEntry) (MemoryEntry, error)
	PatchEntry(ctx context.Context, workspaceID, id string, patch PatchEntryInput) (MemoryEntry, error)
	TouchEntries(ctx context.Context, workspaceID string, ids []string) error
	ArchiveEntries(ctx context.Context, workspaceID string, ids []string) error

	ListBindings(ctx context.Context, workspaceID string) ([]MemoryBinding, error)
	UpsertBinding(ctx context.Context, b MemoryBinding) (MemoryBinding, error)
}

// ResolveBinding selects the effective memory provider using PaperClip's
// precedence: Agent override > Factory override > Workspace default > postgres_builtin.
func ResolveBinding(bindings []MemoryBinding, wsID, factoryID, agentID string) MemoryBinding {
	find := func(kind, id string) (MemoryBinding, bool) {
		if strings.TrimSpace(id) == "" {
			return MemoryBinding{}, false
		}
		for _, b := range bindings {
			if b.WorkspaceID == wsID && b.TargetKind == kind && b.TargetID == id {
				return b, true
			}
		}
		return MemoryBinding{}, false
	}
	if b, ok := find(ScopeAgent, agentID); ok {
		return b
	}
	if b, ok := find(ScopeFactory, factoryID); ok {
		return b
	}
	if b, ok := find(ScopeWorkspace, wsID); ok {
		return b
	}
	return MemoryBinding{
		WorkspaceID: wsID,
		TargetKind:  ScopeWorkspace,
		TargetID:    wsID,
		ProviderKey: ProviderPostgresBuiltin,
		Config:      map[string]any{},
		AutoHydrate: true,
		AutoCapture: false,
	}
}

// BuildPreRunMemoryBlock assembles a bounded, priority-ordered memory block for
// prompt injection while honoring AEGIS's Blind Review isolation.
func BuildPreRunMemoryBlock(entries []MemoryEntry, binding MemoryBinding, req HydrateRequest) HydrateResult {
	maxTokens := req.MaxTokens
	if maxTokens <= 0 {
		maxTokens = 1200
	}
	// Filter active entries matching requested workspace / factory / agent scopes.
	candidates := make([]MemoryEntry, 0, len(entries))
	for _, e := range entries {
		if e.Archived || e.WorkspaceID != req.WorkspaceID {
			continue
		}
		match := false
		switch e.ScopeKind {
		case ScopeWorkspace:
			match = e.ScopeID == req.WorkspaceID
		case ScopeFactory:
			match = req.FactoryID != "" && e.ScopeID == req.FactoryID
		case ScopeAgent:
			match = req.AgentID != "" && e.ScopeID == req.AgentID
		}
		if !match {
			continue
		}
		// Blind Review Mode: omit lessons/decisions authored on the same work item
		// so the reviewer never inherits the implementer's self-summary.
		if req.BlindReview && req.WorkItemID != "" && e.Provenance.WorkItemID == req.WorkItemID {
			if e.Kind == KindLesson || e.Kind == KindDecision {
				continue
			}
		}
		candidates = append(candidates, e)
	}

	// Priority: locked > user_saved > factory/workspace rules > most recently used.
	sort.SliceStable(candidates, func(i, j int) bool {
		a, b := candidates[i], candidates[j]
		if a.Locked != b.Locked {
			return a.Locked
		}
		if a.UserSaved != b.UserSaved {
			return a.UserSaved
		}
		aRule := a.Kind == KindRule || a.Kind == KindPlaybook
		bRule := b.Kind == KindRule || b.Kind == KindPlaybook
		if aRule != bRule {
			return aRule
		}
		return a.LastUsedAt.After(b.LastUsedAt)
	})

	included := make([]MemoryEntry, 0, len(candidates))
	var lines []string
	usedTokens := 0
	omitted := 0
	for _, e := range candidates {
		line := fmt.Sprintf("- [%s/%s] %s: %s", e.ScopeKind, e.Kind, strings.TrimSpace(e.Title), strings.TrimSpace(e.Content))
		cost := estimateTokens(line)
		if usedTokens+cost > maxTokens {
			omitted++
			continue
		}
		usedTokens += cost
		included = append(included, e)
		lines = append(lines, line)
	}

	block := ""
	if len(lines) > 0 {
		header := "## Hydrated Factory & Agent Memory\n"
		if req.BlindReview {
			header = "## Hydrated Factory Rules (Blind Review Mode)\n"
		}
		block = header + strings.Join(lines, "\n")
	}
	return HydrateResult{
		Binding:         binding,
		IncludedEntries: included,
		PromptBlock:     block,
		EstimatedTokens: usedTokens,
		OmittedCount:    omitted,
	}
}

// RunLRUCuration runs OpenBot's LRU eviction algorithm over active entries in a
// scope, protecting locked and user_saved records.
func RunLRUCuration(ctx context.Context, st Store, wsID, scopeKind, scopeID string, maxActive int) (CurationResult, error) {
	entries, err := st.ListEntries(ctx, ListFilter{
		WorkspaceID:     wsID,
		ScopeKind:       scopeKind,
		ScopeID:         scopeID,
		IncludeArchived: false,
		Limit:           500,
	})
	if err != nil {
		return CurationResult{}, err
	}
	recs := make([]knowledge.MemoryRecord, 0, len(entries))
	for _, e := range entries {
		recs = append(recs, knowledge.MemoryRecord{
			ID:         e.ID,
			Locked:     e.Locked,
			UserSaved:  e.UserSaved,
			LastUsedAt: e.LastUsedAt,
			UpdatedAt:  e.UpdatedAt,
			Archived:   e.Archived,
		})
	}
	kept, archived := knowledge.CurateLRUMemories(recs, maxActive)
	archivedIDs := make([]string, 0, len(archived))
	for _, a := range archived {
		archivedIDs = append(archivedIDs, a.ID)
	}
	if len(archivedIDs) > 0 {
		if err := st.ArchiveEntries(ctx, wsID, archivedIDs); err != nil {
			return CurationResult{}, err
		}
	}
	return CurationResult{
		KeptCount:     len(kept),
		ArchivedCount: len(archivedIDs),
		ArchivedIDs:   archivedIDs,
	}, nil
}

// MemoryFallbackStore is the standalone/in-memory implementation.
type MemoryFallbackStore struct {
	mu       sync.RWMutex
	entries  map[string]MemoryEntry   // id -> entry
	bindings map[string]MemoryBinding // ws|kind|id -> binding
}

func NewMemoryFallbackStore() *MemoryFallbackStore {
	return &MemoryFallbackStore{
		entries:  map[string]MemoryEntry{},
		bindings: map[string]MemoryBinding{},
	}
}

func (s *MemoryFallbackStore) ListEntries(_ context.Context, f ListFilter) ([]MemoryEntry, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	q := strings.ToLower(strings.TrimSpace(f.Query))
	out := make([]MemoryEntry, 0)
	for _, e := range s.entries {
		if e.WorkspaceID != f.WorkspaceID {
			continue
		}
		if !f.IncludeArchived && e.Archived {
			continue
		}
		if f.ScopeKind != "" && e.ScopeKind != f.ScopeKind {
			continue
		}
		if f.ScopeID != "" && e.ScopeID != f.ScopeID {
			continue
		}
		if q != "" && !strings.Contains(strings.ToLower(e.Title+" "+e.Content), q) {
			continue
		}
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].LastUsedAt.After(out[j].LastUsedAt) })
	if f.Limit > 0 && len(out) > f.Limit {
		out = out[:f.Limit]
	}
	return out, nil
}

func (s *MemoryFallbackStore) CreateEntry(_ context.Context, e MemoryEntry) (MemoryEntry, error) {
	e.WorkspaceID = strings.TrimSpace(e.WorkspaceID)
	e.ScopeKind = strings.TrimSpace(e.ScopeKind)
	e.ScopeID = strings.TrimSpace(e.ScopeID)
	e.Content = strings.TrimSpace(e.Content)
	if e.Kind == "" {
		e.Kind = KindFact
	}
	if e.ScopeKind == "" {
		e.ScopeKind = ScopeWorkspace
	}
	if e.ScopeID == "" {
		e.ScopeID = e.WorkspaceID
	}
	if e.WorkspaceID == "" || e.Content == "" || !ValidScopeKind(e.ScopeKind) || !ValidEntryKind(e.Kind) {
		return MemoryEntry{}, fmt.Errorf("%w: invalid memory entry", ErrInvalidInput)
	}
	now := time.Now().UTC()
	if e.ID == "" {
		e.ID = newID("mem")
	}
	if e.LastUsedAt.IsZero() {
		e.LastUsedAt = now
	}
	e.CreatedAt = now
	e.UpdatedAt = now
	s.mu.Lock()
	s.entries[e.ID] = e
	s.mu.Unlock()
	return e, nil
}

func (s *MemoryFallbackStore) PatchEntry(_ context.Context, workspaceID, id string, patch PatchEntryInput) (MemoryEntry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.entries[id]
	if !ok || e.WorkspaceID != workspaceID {
		return MemoryEntry{}, ErrNotFound
	}
	if patch.Title != nil {
		e.Title = strings.TrimSpace(*patch.Title)
	}
	if patch.Content != nil {
		e.Content = strings.TrimSpace(*patch.Content)
	}
	if patch.Locked != nil {
		e.Locked = *patch.Locked
	}
	if patch.Archived != nil {
		e.Archived = *patch.Archived
	}
	e.UpdatedAt = time.Now().UTC()
	s.entries[id] = e
	return e, nil
}

func (s *MemoryFallbackStore) TouchEntries(_ context.Context, workspaceID string, ids []string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now().UTC()
	for _, id := range ids {
		if e, ok := s.entries[id]; ok && e.WorkspaceID == workspaceID {
			e.UseCount++
			e.LastUsedAt = now
			s.entries[id] = e
		}
	}
	return nil
}

func (s *MemoryFallbackStore) ArchiveEntries(_ context.Context, workspaceID string, ids []string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now().UTC()
	for _, id := range ids {
		if e, ok := s.entries[id]; ok && e.WorkspaceID == workspaceID {
			e.Archived = true
			e.UpdatedAt = now
			s.entries[id] = e
		}
	}
	return nil
}

func (s *MemoryFallbackStore) ListBindings(_ context.Context, workspaceID string) ([]MemoryBinding, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]MemoryBinding, 0)
	for _, b := range s.bindings {
		if b.WorkspaceID == workspaceID {
			out = append(out, b)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].TargetKind+out[i].TargetID < out[j].TargetKind+out[j].TargetID })
	return out, nil
}

func (s *MemoryFallbackStore) UpsertBinding(_ context.Context, b MemoryBinding) (MemoryBinding, error) {
	b.WorkspaceID = strings.TrimSpace(b.WorkspaceID)
	b.TargetKind = strings.TrimSpace(b.TargetKind)
	b.TargetID = strings.TrimSpace(b.TargetID)
	b.ProviderKey = strings.TrimSpace(b.ProviderKey)
	if b.TargetKind == "" {
		b.TargetKind = ScopeWorkspace
	}
	if b.TargetID == "" {
		b.TargetID = b.WorkspaceID
	}
	if b.ProviderKey == "" {
		b.ProviderKey = ProviderPostgresBuiltin
	}
	if b.Config == nil {
		b.Config = map[string]any{}
	}
	if b.WorkspaceID == "" || !ValidScopeKind(b.TargetKind) || !ValidProviderKey(b.ProviderKey) {
		return MemoryBinding{}, fmt.Errorf("%w: invalid memory binding", ErrInvalidInput)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	key := b.WorkspaceID + "|" + b.TargetKind + "|" + b.TargetID
	if existing, ok := s.bindings[key]; ok {
		b.ID = existing.ID
	} else if b.ID == "" {
		b.ID = newID("mbind")
	}
	b.UpdatedAt = time.Now().UTC()
	s.bindings[key] = b
	return b, nil
}
