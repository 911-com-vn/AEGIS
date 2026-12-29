package router

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/knowledge"
)

type stubKBStore struct {
	lastWS string
}

func (s *stubKBStore) ListVaults(_ context.Context, ws string) ([]string, error) {
	s.lastWS = ws
	return []string{"wiki", "skill"}, nil
}
func (s *stubKBStore) Search(_ context.Context, ws, q, mode string, _ []string, _ int) ([]knowledge.Snippet, error) {
	s.lastWS = ws
	return []knowledge.Snippet{{Text: strings.Repeat("x", kbMaxItemText+100), Vault: "wiki", Source: q}}, nil
}
func (s *stubKBStore) Grep(_ context.Context, ws, _, _ string, _ time.Duration) ([]knowledge.Snippet, string, error) {
	s.lastWS = ws
	return []knowledge.Snippet{{Text: "hit", Vault: "wiki"}}, "cur_2", nil
}
func (s *stubKBStore) ReadDocument(_ context.Context, ws, _ string, _, _ int) (string, string, error) {
	s.lastWS = ws
	return "Title", "Body", nil
}
func (s *stubKBStore) ReadChunk(_ context.Context, ws, _ string) (string, string, error) {
	s.lastWS = ws
	return "doc_1", "chunk body", nil
}
func (s *stubKBStore) GetOutline(_ context.Context, ws, _ string) ([]knowledge.OutlineNode, error) {
	s.lastWS = ws
	return []knowledge.OutlineNode{{Level: 1, Title: "Root", Path: "Root"}}, nil
}
func (s *stubKBStore) ListFiles(_ context.Context, ws, _, _ string, _ int) ([]map[string]any, string, error) {
	s.lastWS = ws
	return []map[string]any{{"id": "doc_1"}}, "", nil
}
func (s *stubKBStore) GetMetadata(_ context.Context, ws, _ string) (map[string]any, error) {
	s.lastWS = ws
	return map[string]any{"repo": "aegis"}, nil
}
func (s *stubKBStore) Recent(_ context.Context, ws string, _ int) ([]map[string]any, error) {
	s.lastWS = ws
	return []map[string]any{{"id": "doc_1"}}, nil
}
func (s *stubKBStore) TidyFindings(_ context.Context, ws string, _ int) ([]map[string]any, error) {
	s.lastWS = ws
	return []map[string]any{}, nil
}
func (s *stubKBStore) Health(context.Context) knowledge.Health {
	return knowledge.Health{OK: true}
}

func TestMCPKnowledge11ToolsSecurityAndCaps(t *testing.T) {
	reg := NewMCPRegistry()
	stub := &stubKBStore{}
	RegisterKnowledgeMCPTools(reg, stub)

	tools := reg.ToolsList()
	if len(tools) != 11 {
		t.Fatalf("expected 11 knowledge MCP tools, got %d", len(tools))
	}

	ctx := auth.WithPrincipal(context.Background(), auth.Principal{ID: "agt_1", Workspaces: []string{"ws_real"}})

	// Attempting to pass workspace_id in args must be rejected (DisallowUnknownFields).
	if _, err := reg.Dispatch(ctx, "aegis_kb_search", json.RawMessage(`{"query":"err","workspace_id":"ws_evil"}`)); err == nil {
		t.Fatal("expected unknown workspace_id field to be rejected")
	}

	// Normal search uses principal workspace, caps text, and attaches untrusted notice.
	res, err := reg.Dispatch(ctx, "aegis_kb_search", json.RawMessage(`{"query":"err"}`))
	if err != nil {
		t.Fatalf("search failed: %v", err)
	}
	if stub.lastWS != "ws_real" {
		t.Fatalf("expected principal workspace ws_real, got %q", stub.lastWS)
	}
	m := res.(map[string]any)
	if _, ok := m["_untrusted_notice"]; !ok {
		t.Fatal("missing _untrusted_notice")
	}
	items := m["items"].([]knowledge.Snippet)
	if len(items[0].Text) > kbMaxItemText+len("…") {
		t.Fatalf("expected item text capped, got len=%d", len(items[0].Text))
	}

	// No principal must fail closed.
	if _, err := reg.Dispatch(context.Background(), "aegis_kb_list", json.RawMessage(`{}`)); err == nil {
		t.Fatal("expected unauthenticated call to fail closed")
	}
}
