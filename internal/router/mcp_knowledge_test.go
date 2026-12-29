package router

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"

	"github.com/aegis/aegis/internal/approval"
	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/authz"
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

	// Spoofed principal_id on direct dispatch must be rejected.
	if _, err := reg.Dispatch(ctx, "aegis_kb_list", json.RawMessage(`{"principal_id":"agt_spoofed"}`)); err == nil {
		t.Fatal("expected mismatched principal_id to be rejected")
	}
}

type kbTestIDP map[string]auth.Principal

func (m kbTestIDP) Verify(_ context.Context, rawToken string) (auth.Principal, error) {
	p, ok := m[rawToken]
	if !ok {
		return auth.Principal{}, errors.New("unauthenticated")
	}
	return p, nil
}

func TestMCPKnowledgeLiveHTTPAndJSONRPCWithDefaultPolicy(t *testing.T) {
	reg := NewMCPRegistry()
	stub := &stubKBStore{}
	RegisterKnowledgeMCPTools(reg, stub)

	idp := kbTestIDP{
		"tok-user": {
			ID:         "usr_alice",
			Kind:       auth.KindHuman,
			Workspaces: []string{"ws_real"},
		},
		"tok-svc-read": {
			ID:               "svc_reader",
			Kind:             auth.KindHuman,
			ServiceAccountID: "svc_reader",
			Flags:            []string{authz.ScopeDataRead},
			Workspaces:       []string{"ws_real"},
		},
		"tok-svc-none": {
			ID:               "svc_denied",
			Kind:             auth.KindHuman,
			ServiceAccountID: "svc_denied",
			Flags:            []string{authz.ScopeFactoryRead},
			Workspaces:       []string{"ws_real"},
		},
	}

	app := fiber.New()
	gate := NewPolicyGate(approval.DefaultPolicyConfig(), &fakeApprovalStore{}, nil, nil)
	RegisterMCPToolRoutesWithPolicy(app, idp, reg, gate)

	// 1. All 11 aegis_kb_* tools must succeed (HTTP 200, NOT 202 pending or 400 invalid params)
	// through the live HTTP route where sanitizeMCPArgs injects principal_id.
	cases := []struct {
		tool string
		body string
	}{
		{"aegis_kb_list", `{}`},
		{"aegis_kb_search", `{"query":"deploy"}`},
		{"aegis_kb_grep", `{"pattern":"err"}`},
		{"aegis_kb_read_document", `{"doc_id":"doc_1"}`},
		{"aegis_kb_read_chunk", `{"chunk_id":"chk_1"}`},
		{"aegis_kb_get_outline", `{"doc_id":"doc_1"}`},
		{"aegis_kb_list_files", `{"vault":"wiki"}`},
		{"aegis_kb_get_metadata", `{"doc_id":"doc_1"}`},
		{"aegis_kb_recent", `{"limit":5}`},
		{"aegis_kb_tidy_findings", `{"limit":5}`},
		{"aegis_kb_health", `{}`},
	}
	for _, tc := range cases {
		req := httptest.NewRequest(http.MethodPost, "/mcp/tools/"+tc.tool, bytes.NewBufferString(tc.body))
		req.Header.Set("Authorization", "Bearer tok-user")
		req.Header.Set("Content-Type", "application/json")
		resp, err := app.Test(req)
		if err != nil {
			t.Fatalf("POST /mcp/tools/%s err: %v", tc.tool, err)
		}
		b, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("POST /mcp/tools/%s: want 200, got %d body=%s", tc.tool, resp.StatusCode, string(b))
		}
	}

	// 2. JSON-RPC POST /mcp tools/call must succeed without isError:true.
	rpcReq := httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewBufferString(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"aegis_kb_search","arguments":{"query":"deploy"}}}`))
	rpcReq.Header.Set("Authorization", "Bearer tok-user")
	rpcReq.Header.Set("Content-Type", "application/json")
	rpcResp, err := app.Test(rpcReq)
	if err != nil {
		t.Fatalf("POST /mcp err: %v", err)
	}
	rpcBody, _ := io.ReadAll(rpcResp.Body)
	if rpcResp.StatusCode != http.StatusOK || strings.Contains(string(rpcBody), `"isError":true`) {
		t.Fatalf("POST /mcp failed: status=%d body=%s", rpcResp.StatusCode, string(rpcBody))
	}

	// 3. Unknown fields (and workspace_id spoofing) must STILL be rejected fail-closed.
	badFieldReq := httptest.NewRequest(http.MethodPost, "/mcp/tools/aegis_kb_search", bytes.NewBufferString(`{"query":"deploy","extra":"nope"}`))
	badFieldReq.Header.Set("Authorization", "Bearer tok-user")
	badFieldReq.Header.Set("Content-Type", "application/json")
	badFieldResp, err := app.Test(badFieldReq)
	if err != nil || badFieldResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for unknown field, got status=%v err=%v", badFieldResp, err)
	}

	sameWSReq := httptest.NewRequest(http.MethodPost, "/mcp/tools/aegis_kb_search", bytes.NewBufferString(`{"query":"deploy","workspace_id":"ws_real"}`))
	sameWSReq.Header.Set("Authorization", "Bearer tok-user")
	sameWSReq.Header.Set("Content-Type", "application/json")
	sameWSResp, err := app.Test(sameWSReq)
	if err != nil || sameWSResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for disallowed workspace_id param, got status=%v err=%v", sameWSResp, err)
	}

	// 4. Service account scope enforcement: data:read allowed, missing scope denied (403).
	svcOKReq := httptest.NewRequest(http.MethodPost, "/mcp/tools/aegis_kb_list", bytes.NewBufferString(`{}`))
	svcOKReq.Header.Set("Authorization", "Bearer tok-svc-read")
	svcOKReq.Header.Set("Content-Type", "application/json")
	if resp, err := app.Test(svcOKReq); err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for service account with data:read, got status=%v err=%v", resp, err)
	}
	svcDenyReq := httptest.NewRequest(http.MethodPost, "/mcp/tools/aegis_kb_list", bytes.NewBufferString(`{}`))
	svcDenyReq.Header.Set("Authorization", "Bearer tok-svc-none")
	svcDenyReq.Header.Set("Content-Type", "application/json")
	if resp, err := app.Test(svcDenyReq); err != nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for service account without data:read, got status=%v err=%v", resp, err)
	}
}
