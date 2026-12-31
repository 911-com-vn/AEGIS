package router

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/cluster"
	"github.com/aegis/aegis/internal/decision"
)

func TestNodeDecisionMCPToolsAuthAndDispatch(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(decision.CreateDecisionResponse{
			Answers: map[string]decision.Answer{
				"rel_0": {Type: decision.QuestionTypeScore, Score: 3.0, Confidence: 0.94},
			},
			Usage: decision.Usage{TotalInputTokens: 1500},
		})
	}))
	defer srv.Close()

	cli := decision.NewClient(decision.Config{
		Enabled:       true,
		Provider:      "gemini",
		Model:         decision.DefaultModel,
		Endpoint:      srv.URL,
		APIKey:        "test-key",
		Timeout:       2 * time.Second,
		AllowLoopback: true,
	})
	runs := cluster.NewRunStateStore()
	runs.SetRecord(cluster.RunRecord{RunID: "run_mcp_1", WorkspaceID: "ws_1", Status: cluster.RunRunning})

	proxy := NewDecisionProxy(DecisionProxyConfig{Client: cli, Runs: runs})
	reg := NewMCPRegistry()
	RegisterNodeDecisionMCPTools(reg, proxy, runs)

	// Confirm all 3 tools are registered visibly.
	names := map[string]bool{}
	for _, tool := range reg.ToolsList() {
		names[tool.Name] = true
	}
	for _, want := range []string{"aegis_rank_candidates", "aegis_triage_failure", "aegis_check_proof"} {
		if !names[want] {
			t.Fatalf("expected MCP tool %q in ToolsList", want)
		}
	}

	// Unauthenticated context MUST fail closed.
	if _, err := reg.Dispatch(context.Background(), "aegis_rank_candidates", json.RawMessage(`{"query":"q","candidates":[{"id":"a.go","text":"x"}]}`)); err == nil {
		t.Fatalf("expected unauthenticated dispatch to fail")
	}

	// Authenticated run principal succeeds.
	ctx := auth.WithPrincipal(context.Background(), auth.Principal{
		ID:         "agent_1",
		Kind:       auth.KindAgent,
		RunID:      "run_mcp_1",
		Workspaces: []string{"ws_1"},
	})
	out, err := reg.Dispatch(ctx, "aegis_rank_candidates", json.RawMessage(`{"query":"auth bug","candidates":[{"id":"a.go","text":"func Auth() {}"}],"top_k":1}`))
	if err != nil {
		t.Fatalf("authenticated dispatch failed: %v", err)
	}
	resp, ok := out.(DecisionProxyResponse)
	if !ok || !resp.OK || resp.Op != "rank_candidates" {
		t.Fatalf("unexpected MCP tool response: %#v", out)
	}
}
