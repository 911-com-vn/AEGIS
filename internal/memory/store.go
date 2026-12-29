package memory

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

// Store persists Factory & Agent memory entries and provider bindings.
type Store interface {
	ListEntries(ctx context.Context, f ListFilter) ([]MemoryEntry, error)
	ListForHydration(ctx context.Context, workspaceID, factoryID, agentID, userID string) ([]MemoryEntry, error)
	ListEvictionCandidates(ctx context.Context, workspaceID, scopeKind, scopeID string) ([]MemoryEntry, error)
	GetEntry(ctx context.Context, workspaceID, id string) (MemoryEntry, error)
	CreateEntry(ctx context.Context, e MemoryEntry) (MemoryEntry, error)
	PatchEntry(ctx context.Context, workspaceID, id string, patch PatchEntryInput, actorIsHuman bool) (MemoryEntry, error)
	TouchEntries(ctx context.Context, workspaceID string, ids []string) error
	ArchiveEntries(ctx context.Context, workspaceID string, ids []string) error

	ListBindings(ctx context.Context, workspaceID string) ([]MemoryBinding, error)
	UpsertBinding(ctx context.Context, b MemoryBinding) (MemoryBinding, error)
}

func cloneAnyMap(in map[string]any) map[string]any {
	if in == nil {
		return map[string]any{}
	}
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func normalizePatch(patch PatchEntryInput) (PatchEntryInput, error) {
	var out PatchEntryInput
	if patch.Title != nil {
		t := strings.TrimSpace(*patch.Title)
		out.Title = &t
	}
	if patch.Content != nil {
		c := strings.TrimSpace(*patch.Content)
		if c == "" {
			return PatchEntryInput{}, fmt.Errorf("%w: content cannot be empty", ErrInvalidInput)
		}
		out.Content = &c
	}
	out.Locked = patch.Locked
	out.Archived = patch.Archived
	out.ApprovedBy = patch.ApprovedBy
	return out, nil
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
				b.Config = cloneAnyMap(b.Config)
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
// prompt injection while honoring binding.AutoHydrate and AEGIS's strict Blind
// Review isolation.
func BuildPreRunMemoryBlock(entries []MemoryEntry, binding MemoryBinding, req HydrateRequest) HydrateResult {
	if !binding.AutoHydrate {
		return HydrateResult{
			Binding:         binding,
			IncludedEntries: []MemoryEntry{},
			PromptBlock:     "",
			EstimatedTokens: 0,
			OmittedCount:    0,
		}
	}
	maxTokens := req.MaxTokens
	if maxTokens <= 0 {
		maxTokens = 1200
	}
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
		case ScopeUser:
			match = req.UserID != "" && e.ScopeID == req.UserID
		}
		if !match {
			continue
		}
		// P1-2 Blind Review isolation: omit ALL entries tied to the same WorkItemID
		// regardless of kind (including default KindFact), unless it is a locked
		// human-saved workspace/factory rule.
		if req.BlindReview && req.WorkItemID != "" && e.Provenance.WorkItemID == req.WorkItemID {
			isImmutableOrgRule := e.Locked && e.UserSaved && (e.ScopeKind == ScopeWorkspace || e.ScopeKind == ScopeFactory)
			if !isImmutableOrgRule {
				continue
			}
		}
		candidates = append(candidates, e)
	}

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

// RunLRUCuration evicts the oldest unlocked, non-user-saved active memories
// when active count exceeds maxActive (P1-3: protects both locked AND user_saved
// and inspects oldest-first so >500 entries never starve eviction).
func RunLRUCuration(ctx context.Context, st Store, wsID, scopeKind, scopeID string, maxActive int) (CurationResult, error) {
	if maxActive <= 0 {
		maxActive = 1
	}
	all, err := st.ListEvictionCandidates(ctx, wsID, scopeKind, scopeID)
	if err != nil {
		return CurationResult{}, err
	}
	if len(all) <= maxActive {
		return CurationResult{
			KeptCount:     len(all),
			ArchivedCount: 0,
			ArchivedIDs:   []string{},
		}, nil
	}

	// Protect locked and user_saved entries unconditionally.
	protectedCount := 0
	evictable := make([]MemoryEntry, 0, len(all))
	for _, e := range all {
		if e.Locked || e.UserSaved {
			protectedCount++
		} else {
			evictable = append(evictable, e)
		}
	}
	sort.SliceStable(evictable, func(i, j int) bool {
		at, bt := evictable[i].LastUsedAt, evictable[j].LastUsedAt
		if at.IsZero() {
			at = evictable[i].UpdatedAt
		}
		if bt.IsZero() {
			bt = evictable[j].UpdatedAt
		}
		return at.Before(bt)
	})

	toArchive := len(all) - maxActive
	if toArchive > len(evictable) {
		toArchive = len(evictable)
	}
	archivedIDs := make([]string, 0, toArchive)
	for i := 0; i < toArchive; i++ {
		archivedIDs = append(archivedIDs, evictable[i].ID)
	}
	if len(archivedIDs) > 0 {
		if err := st.ArchiveEntries(ctx, wsID, archivedIDs); err != nil {
			return CurationResult{}, err
		}
	}
	kept := protectedCount + (len(evictable) - toArchive)
	return CurationResult{
		KeptCount:     kept,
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

func sortEntriesByRank(out []MemoryEntry) {
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Locked != b.Locked {
			return a.Locked
		}
		if a.UserSaved != b.UserSaved {
			return a.UserSaved
		}
		return a.LastUsedAt.After(b.LastUsedAt)
	})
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
		if e.ScopeKind == ScopeUser && (f.UserID == "" || e.ScopeID != f.UserID) {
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
	sortEntriesByRank(out)
	limit := f.Limit
	if limit <= 0 || limit > 500 {
		limit = 200
	}
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (s *MemoryFallbackStore) ListForHydration(_ context.Context, workspaceID, factoryID, agentID, userID string) ([]MemoryEntry, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]MemoryEntry, 0)
	for _, e := range s.entries {
		if e.WorkspaceID != workspaceID || e.Archived {
			continue
		}
		if (e.ScopeKind == ScopeWorkspace && e.ScopeID == workspaceID) ||
			(factoryID != "" && e.ScopeKind == ScopeFactory && e.ScopeID == factoryID) ||
			(agentID != "" && e.ScopeKind == ScopeAgent && e.ScopeID == agentID) ||
			(userID != "" && e.ScopeKind == ScopeUser && e.ScopeID == userID) {
			out = append(out, e)
		}
	}
	sortEntriesByRank(out)
	return out, nil
}

func (s *MemoryFallbackStore) ListEvictionCandidates(_ context.Context, workspaceID, scopeKind, scopeID string) ([]MemoryEntry, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]MemoryEntry, 0)
	for _, e := range s.entries {
		if e.WorkspaceID != workspaceID || e.Archived {
			continue
		}
		if (scopeKind != "" || e.ScopeKind == ScopeUser) && e.ScopeKind != scopeKind {
			continue
		}
		if scopeID != "" && e.ScopeID != scopeID {
			continue
		}
		out = append(out, e)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].LastUsedAt.Before(out[j].LastUsedAt) })
	return out, nil
}

func (s *MemoryFallbackStore) GetEntry(_ context.Context, workspaceID, id string) (MemoryEntry, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	e, ok := s.entries[id]
	if !ok || e.WorkspaceID != workspaceID {
		return MemoryEntry{}, ErrNotFound
	}
	return e, nil
}

func (s *MemoryFallbackStore) CreateEntry(_ context.Context, e MemoryEntry) (MemoryEntry, error) {
	e.WorkspaceID = strings.TrimSpace(e.WorkspaceID)
	e.ScopeKind = strings.TrimSpace(e.ScopeKind)
	e.ScopeID = strings.TrimSpace(e.ScopeID)
	e.Title = strings.TrimSpace(e.Title)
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
	if !validEntry(e) {
		return MemoryEntry{}, fmt.Errorf("%w: invalid memory entry", ErrInvalidInput)
	}
	now := time.Now().UTC()
	// P0-1: Always generate ID server-side to prevent cross-tenant overwrite.
	e.ID = newID("mem")
	e.UseCount = 0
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

func (s *MemoryFallbackStore) PatchEntry(_ context.Context, workspaceID, id string, patch PatchEntryInput, actorIsHuman bool) (MemoryEntry, error) {
	norm, err := normalizePatch(patch)
	if err != nil {
		return MemoryEntry{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.entries[id]
	if !ok || e.WorkspaceID != workspaceID {
		return MemoryEntry{}, ErrNotFound
	}
	if !actorIsHuman && e.Locked {
		return MemoryEntry{}, ErrLockedImmutable
	}
	if norm.Title != nil {
		e.Title = *norm.Title
	}
	if norm.Content != nil {
		e.Content = *norm.Content
	}
	if norm.Locked != nil {
		e.Locked = *norm.Locked
	}
	if norm.Archived != nil {
		e.Archived, e.RetireProposed, e.MergedInto = *norm.Archived, "", ""
		if !e.Archived {
			e.LastUsedAt = time.Now().UTC()
		}
	}
	if norm.ApprovedBy != nil {
		e.ApprovedBy = *norm.ApprovedBy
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
			b.Config = cloneAnyMap(b.Config)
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
	b.Config = cloneAnyMap(b.Config)
	if b.WorkspaceID == "" || !validTarget(b.TargetKind) || !ValidProviderKey(b.ProviderKey) {
		return MemoryBinding{}, fmt.Errorf("%w: invalid memory binding", ErrInvalidInput)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	key := b.WorkspaceID + "|" + b.TargetKind + "|" + b.TargetID
	if existing, ok := s.bindings[key]; ok {
		b.ID = existing.ID
	} else {
		b.ID = newID("mbind")
	}
	b.UpdatedAt = time.Now().UTC()
	s.bindings[key] = b
	b.Config = cloneAnyMap(b.Config)
	return b, nil
}
