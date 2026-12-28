package memory

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestResolveBinding_Precedence(t *testing.T) {
	bindings := []MemoryBinding{
		{WorkspaceID: "ws_1", TargetKind: ScopeWorkspace, TargetID: "ws_1", ProviderKey: ProviderLocalMarkdown},
		{WorkspaceID: "ws_1", TargetKind: ScopeFactory, TargetID: "fac_1", ProviderKey: ProviderMCPMem0},
		{WorkspaceID: "ws_1", TargetKind: ScopeAgent, TargetID: "agt_1", ProviderKey: ProviderMCPCognee},
	}

	if b := ResolveBinding(bindings, "ws_1", "fac_1", "agt_1"); b.ProviderKey != ProviderMCPCognee {
		t.Fatalf("expected agent override mcp_cognee, got %s", b.ProviderKey)
	}
	if b := ResolveBinding(bindings, "ws_1", "fac_1", "agt_other"); b.ProviderKey != ProviderMCPMem0 {
		t.Fatalf("expected factory override mcp_mem0, got %s", b.ProviderKey)
	}
	if b := ResolveBinding(bindings, "ws_1", "fac_other", "agt_other"); b.ProviderKey != ProviderLocalMarkdown {
		t.Fatalf("expected workspace default local_markdown, got %s", b.ProviderKey)
	}
	if b := ResolveBinding(nil, "ws_2", "", ""); b.ProviderKey != ProviderPostgresBuiltin {
		t.Fatalf("expected builtin fallback, got %s", b.ProviderKey)
	}
}

func TestBuildPreRunMemoryBlock_BlindReviewAndLRU(t *testing.T) {
	ctx := context.Background()
	st := NewMemoryFallbackStore()

	// Locked factory rule + unlocked agent lesson on wi_1 + old agent fact.
	_, _ = st.CreateEntry(ctx, MemoryEntry{
		WorkspaceID: "ws_1", ScopeKind: ScopeFactory, ScopeID: "fac_1", Kind: KindRule,
		Title: "Immutable Migrations", Content: "Never edit 0005-0055", Locked: true,
	})
	_, _ = st.CreateEntry(ctx, MemoryEntry{
		WorkspaceID: "ws_1", ScopeKind: ScopeAgent, ScopeID: "agt_1", Kind: KindLesson,
		Title: "Coder Self Note", Content: "I think my PR is great",
		Provenance: Provenance{WorkItemID: "wi_1"},
	})
	oldTime := time.Now().UTC().Add(-48 * time.Hour)
	_, _ = st.CreateEntry(ctx, MemoryEntry{
		WorkspaceID: "ws_1", ScopeKind: ScopeAgent, ScopeID: "agt_1", Kind: KindFact,
		Title: "Old Fact", Content: "Outdated temp note", LastUsedAt: oldTime,
	})

	all, _ := st.ListEntries(ctx, ListFilter{WorkspaceID: "ws_1"})
	res := BuildPreRunMemoryBlock(all, ResolveBinding(nil, "ws_1", "fac_1", "agt_1"), HydrateRequest{
		WorkspaceID: "ws_1", FactoryID: "fac_1", AgentID: "agt_1", WorkItemID: "wi_1", BlindReview: true,
	})
	if !strings.Contains(res.PromptBlock, "Immutable Migrations") {
		t.Fatalf("expected locked factory rule in blind review block")
	}
	if strings.Contains(res.PromptBlock, "Coder Self Note") {
		t.Fatalf("blind review MUST omit implementer lesson for same work_item_id")
	}

	// LRU curation on agent scope with maxActive=1 must evict oldest unlocked.
	cur, err := RunLRUCuration(ctx, st, "ws_1", ScopeAgent, "agt_1", 1)
	if err != nil || cur.ArchivedCount != 1 || cur.KeptCount != 1 {
		t.Fatalf("unexpected curation result: %+v err=%v", cur, err)
	}
}
