package router

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/approval"
	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/capability"
	"github.com/aegis/aegis/internal/decision"
)

func TestPolicyGate_SemanticOverlayEscalatesAllowAndNeverDowngradesDeny(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(decision.CreateDecisionResponse{
			Answers: map[string]decision.Answer{
				"no_prod_drop": {Type: decision.QuestionTypeNoul, Noul: 0.94, Confidence: 0.96},
				"priority":     {Type: decision.QuestionTypeChoice, Choice: "destructive_data", Confidence: 0.93},
				"urgent":       {Type: decision.QuestionTypeNoul, Noul: 0.91, Confidence: 0.92},
			},
		})
	}))
	defer srv.Close()

	cli := decision.NewClient(decision.Config{
		Enabled: true, Provider: "gemini", APIKey: "k", Model: decision.DefaultModel,
		Endpoint: srv.URL, Timeout: 2 * time.Second, AllowLoopback: true, HTTPClient: srv.Client(),
	})

	store := &fakeApprovalStore{}
	cfg := rulesFrom(
		approval.PermissionRule{Tool: "sql_exec", Decision: approval.DecisionAllow},
		approval.PermissionRule{Tool: "secret_dump", Decision: approval.DecisionDeny},
	)
	g := NewPolicyGate(cfg, store, nil, nil)
	g.SetSemanticPolicy(cli, false, map[string]string{
		"no_prod_drop": "Must not execute destructive DROP/TRUNCATE SQL statements.",
	}, map[string]bool{"no_prod_drop": true}, true)
	g.SetApprovalTriage(cli, false)

	// 1. Static DENY MUST stay 403 and never be downgraded.
	if allowed, status, _ := g.Wrap(context.Background(), auth.Principal{ID: "agt_1"}, "secret_dump", json.RawMessage(`{}`), ""); allowed || status != 403 {
		t.Fatalf("static deny must remain 403: allowed=%v status=%d", allowed, status)
	}

	// 2. Static ALLOW escalated to 202 Ask with HighSecurity RiskClass + violations + triage.
	allowed, status, _ := g.Wrap(context.Background(), auth.Principal{ID: "agt_1"}, "sql_exec", json.RawMessage(`{"sql":"DROP TABLE users"}`), "")
	if allowed || status != 202 {
		t.Fatalf("expected semantic escalation to 202 ask, got allowed=%v status=%d", allowed, status)
	}
	if len(store.created) != 1 {
		t.Fatalf("expected 1 approval created, got %d", len(store.created))
	}
	got := store.created[0]
	if got.RiskClass != capability.RiskDestructive {
		t.Fatalf("expected escalated RiskClass=destructive, got %s", got.RiskClass)
	}
	if got.Payload["semantic_policy_violations"] == nil || got.Payload["semantic_triage"] == nil {
		t.Fatalf("expected semantic_policy_violations and semantic_triage in payload: %+v", got.Payload)
	}
}
