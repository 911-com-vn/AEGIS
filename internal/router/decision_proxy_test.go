package router

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/cluster"
	"github.com/aegis/aegis/internal/decision"
)

func TestDecisionProxySovereignQuotaRunBindingAndAllowlist(t *testing.T) {
	var outboundCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		outboundCalls.Add(1)
		_ = json.NewEncoder(w).Encode(decision.CreateDecisionResponse{
			Answers: map[string]decision.Answer{
				"tier": {Type: decision.QuestionTypeChoice, Choice: "easy", Confidence: 0.95},
			},
			Usage: decision.Usage{TotalInputTokens: 3000},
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
	runs.SetRecord(cluster.RunRecord{RunID: "run_1", WorkspaceID: "ws_cloud", Status: cluster.RunRunning})
	runs.SetRecord(cluster.RunRecord{RunID: "run_sov", WorkspaceID: "ws_sovereign", Status: cluster.RunRunning})

	proxy := NewDecisionProxy(DecisionProxyConfig{
		Client: cli,
		Runs:   runs,
		IsSovereign: func(ws string) bool {
			return ws == "ws_sovereign"
		},
		MaxCallsPerRun:  2,
		MaxTokensPerRun: 5000,
	})

	// 1. Unknown run rejected fail-closed with 0 outbound calls.
	if resp, err := proxy.HandleOp(context.Background(), "ws_cloud", "run_unknown", "classify_tier", json.RawMessage(`{"prompt":"hi"}`)); !errors.Is(err, ErrDecisionRunInvalid) || !resp.Fallback {
		t.Fatalf("expected ErrDecisionRunInvalid, got resp=%+v err=%v", resp, err)
	}
	// 2. Workspace mismatch rejected.
	if _, err := proxy.HandleOp(context.Background(), "ws_other", "run_1", "classify_tier", json.RawMessage(`{"prompt":"hi"}`)); !errors.Is(err, ErrDecisionRunInvalid) {
		t.Fatalf("expected workspace mismatch rejection, got %v", err)
	}
	// 3. Sovereign workspace blocked authoritatively with 0 outbound calls.
	respSov, err := proxy.HandleOp(context.Background(), "ws_sovereign", "run_sov", "classify_tier", json.RawMessage(`{"prompt":"hi"}`))
	if err != nil || !respSov.Fallback || respSov.Reason != "sovereign" || outboundCalls.Load() != 0 {
		t.Fatalf("expected authoritative sovereign block with 0 outbound calls, got resp=%+v err=%v calls=%d", respSov, err, outboundCalls.Load())
	}
	// 4. Unknown op rejected by allowlist.
	if _, err := proxy.HandleOp(context.Background(), "ws_cloud", "run_1", "raw_prompt_forward", json.RawMessage(`{}`)); !errors.Is(err, ErrDecisionOpUnknown) {
		t.Fatalf("expected ErrDecisionOpUnknown, got %v", err)
	}

	// 5. Valid op succeeds (call #2 after unknown_op consumed call #1 -> let's use fresh run_2 to test exact quota).
	runs.SetRecord(cluster.RunRecord{RunID: "run_2", WorkspaceID: "ws_cloud", Status: cluster.RunRunning})
	resp1, err := proxy.HandleOp(context.Background(), "ws_cloud", "run_2", "classify_tier", json.RawMessage(`{"prompt":"fix typo"}`))
	if err != nil || !resp1.OK {
		t.Fatalf("expected ok on call 1, got resp=%+v err=%v", resp1, err)
	}
	// Call 2 succeeds and pushes total tokens to 6000 > 5000 limit.
	resp2, err := proxy.HandleOp(context.Background(), "ws_cloud", "run_2", "classify_tier", json.RawMessage(`{"prompt":"fix typo 2"}`))
	if err != nil || !resp2.OK {
		t.Fatalf("expected ok on call 2, got resp=%+v err=%v", resp2, err)
	}
	// Call 3 MUST fail with ErrDecisionQuotaExceeded (token/call cap).
	resp3, err := proxy.HandleOp(context.Background(), "ws_cloud", "run_2", "classify_tier", json.RawMessage(`{"prompt":"fix typo 3"}`))
	if !errors.Is(err, ErrDecisionQuotaExceeded) || !resp3.Fallback {
		t.Fatalf("expected ErrDecisionQuotaExceeded on call 3, got resp=%+v err=%v", resp3, err)
	}
}

func TestParseDecisionProxySubject(t *testing.T) {
	ws, rid, ok := parseDecisionProxySubject("aegis.v1.ws_abc.decision.run_123.eval")
	if !ok || ws != "ws_abc" || rid != "run_123" {
		t.Fatalf("unexpected parse: ws=%q rid=%q ok=%v", ws, rid, ok)
	}
	if _, _, ok := parseDecisionProxySubject("aegis.v1.ws_abc.run.run_123.decision.eval"); ok {
		t.Fatalf("expected JetStream-overlapping subject to fail")
	}
}
