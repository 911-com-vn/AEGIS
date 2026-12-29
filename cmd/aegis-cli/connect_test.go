package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestAegisConnectIdempotentPreservesConfigAndRefusesCorrupt(t *testing.T) {
	var mintCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/service-accounts":
			n := mintCalls.Add(1)
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"account": map[string]any{"id": "svc_test_1"},
				"token":   map[string]any{"id": "tok_1", "token": "aegis_sa_secret_" + string(rune('0'+n))},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/mcp":
			if !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer aegis_sa_secret_") {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      1,
				"result": map[string]any{
					"tools": []map[string]any{{"name": "aegis_factory_list"}, {"name": "aegis_docs_search"}},
				},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	home := t.TempDir()
	appData := filepath.Join(home, "AppData", "Roaming")

	// Pre-populate Claude Code config with another user MCP server that MUST be preserved.
	claudePath := filepath.Join(home, ".claude.json")
	if err := os.WriteFile(claudePath, []byte(`{"theme":"dark","mcpServers":{"user-other":{"url":"https://other.example/mcp"}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	// Pre-populate Codex config with existing user settings.
	codexDir := filepath.Join(home, ".codex")
	_ = os.MkdirAll(codexDir, 0o700)
	if err := os.WriteFile(filepath.Join(codexDir, "config.toml"), []byte("model = \"gpt-5\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	opts := connectOptions{
		GatewayURL:  srv.URL,
		AdminToken:  "admin_tok",
		WorkspaceID: "ws_default",
		ServerName:  "aegis",
		Clients:     []string{"claude-code", "claude-desktop", "codex", "cursor"},
		ExpiresDays: 90,
		HomeDir:     home,
		AppDataDir:  appData,
		OSName:      "windows",
		HTTPClient:  srv.Client(),
	}

	// Run 1: connects all 4 clients and verifies live tools/list.
	res1, code1 := executeConnect(opts)
	if code1 != connectExitOK || len(res1) != 4 {
		t.Fatalf("run 1: code=%d res=%+v", code1, res1)
	}
	for _, r := range res1 {
		if r.Status != "connected" || r.ToolsCount != 2 {
			t.Fatalf("expected connected with 2 tools, got %+v", r)
		}
	}
	if mintCalls.Load() != 4 {
		t.Fatalf("expected 4 mint calls, got %d", mintCalls.Load())
	}

	// Verify user's existing Claude Code settings & other server were preserved.
	rawClaude, _ := os.ReadFile(claudePath)
	if !strings.Contains(string(rawClaude), "user-other") || !strings.Contains(string(rawClaude), `"theme"`) {
		t.Fatalf("claude config lost user entries: %s", rawClaude)
	}
	rawCodex, _ := os.ReadFile(filepath.Join(codexDir, "config.toml"))
	if !strings.Contains(string(rawCodex), `model = "gpt-5"`) {
		t.Fatalf("codex config lost user settings: %s", rawCodex)
	}

	// Run 2 (idempotent): nothing changes and ZERO new tokens minted.
	res2, code2 := executeConnect(opts)
	if code2 != connectExitOK {
		t.Fatalf("run 2: code=%d res=%+v", code2, res2)
	}
	for _, r := range res2 {
		if r.Status != "unchanged" {
			t.Fatalf("expected unchanged on second run, got %+v", r)
		}
	}
	if mintCalls.Load() != 4 {
		t.Fatalf("idempotent re-run minted unexpected tokens: %d", mintCalls.Load())
	}

	// Corrupt Cursor config: connect MUST fail and NEVER overwrite the corrupt file.
	cursorPath := filepath.Join(home, ".cursor", "mcp.json")
	corruptBody := "{not valid json"
	if err := os.WriteFile(cursorPath, []byte(corruptBody), 0o600); err != nil {
		t.Fatal(err)
	}
	optsCursor := opts
	optsCursor.Clients = []string{"cursor"}
	resCorrupt, codeCorrupt := executeConnect(optsCursor)
	if codeCorrupt != connectExitFailure || resCorrupt[0].Status != "failed" {
		t.Fatalf("expected corrupt config failure, got code=%d res=%+v", codeCorrupt, resCorrupt)
	}
	afterCorrupt, _ := os.ReadFile(cursorPath)
	if string(afterCorrupt) != corruptBody {
		t.Fatalf("corrupt config was overwritten! got %q", afterCorrupt)
	}

	// Disconnect removes entry while keeping user-other intact.
	optsDisc := opts
	optsDisc.Clients = []string{"claude-code", "codex"}
	resDisc, codeDisc := executeDisconnect(optsDisc)
	if codeDisc != connectExitOK || resDisc[0].Status != "disconnected" || resDisc[1].Status != "disconnected" {
		t.Fatalf("disconnect failed: code=%d res=%+v", codeDisc, resDisc)
	}
	rawClaudeAfter, _ := os.ReadFile(claudePath)
	if !strings.Contains(string(rawClaudeAfter), "user-other") || strings.Contains(string(rawClaudeAfter), `"aegis"`) {
		t.Fatalf("disconnect corrupted claude config: %s", rawClaudeAfter)
	}
}

func TestClientConfigPathLinuxAndWindows(t *testing.T) {
	winPath, err := clientConfigPath("claude-desktop", "windows", `C:\Users\alice`, `C:\Users\alice\AppData\Roaming`)
	if err != nil || !strings.HasSuffix(filepath.ToSlash(winPath), "Claude/claude_desktop_config.json") {
		t.Fatalf("windows claude-desktop path = %q err=%v", winPath, err)
	}
	linPath, err := clientConfigPath("claude-desktop", "linux", "/home/alice", "")
	if err != nil || !strings.HasSuffix(filepath.ToSlash(linPath), ".config/Claude/claude_desktop_config.json") {
		t.Fatalf("linux claude-desktop path = %q err=%v", linPath, err)
	}
}
