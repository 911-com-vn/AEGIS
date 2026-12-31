package workitem

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/decision"
	"github.com/aegis/aegis/internal/factory/blueprint"
	"github.com/aegis/aegis/internal/factory/definition"
)

func testDecision2Client(t *testing.T, handler http.HandlerFunc) *decision.Client {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	return decision.NewClient(decision.Config{
		Enabled:       true,
		Provider:      "gemini",
		APIKey:        "test-key",
		Model:         decision.DefaultModel,
		Endpoint:      srv.URL,
		Timeout:       2 * time.Second,
		AllowLoopback: true,
		HTTPClient:    srv.Client(),
	})
}

func TestDecision2FastPathTransition_SkipsForemanContainer(t *testing.T) {
	store := newWIFStore()
	enq := &wifEnqueuer{}
	cli := testDecision2Client(t, func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(decision.CreateDecisionResponse{
			Answers: map[string]decision.Answer{
				"next_edge":      {Type: decision.QuestionTypeChoice, Choice: "edge_0", Confidence: 0.96},
				"clear_decision": {Type: decision.QuestionTypeNoul, Noul: 0.95, Confidence: 0.96},
			},
		})
	})

	svc := NewService(Config{
		Store:          store,
		Enqueuer:       enq,
		DecisionClient: cli,
	})

	wi := WorkItem{
		ID: "wi_d2_fast", WorkspaceID: "ws_1", FactoryID: "fac_1",
		Title: "Fix UTF-8 truncation", State: StateRunning, CurrentStage: "review",
		Result: map[string]any{}, SourceRef: map[string]any{},
	}
	store.items[wi.ID] = wi
	sr := StageRun{
		ID: "stgr_rev1", WorkItemID: wi.ID, Stage: "review", Worker: "review",
		Kind: KindStage, State: "completed", Attempt: 1,
		OutputJSON: map[string]any{"summary": "Approved. Clean fix and solid tests."},
	}
	_ = store.CreateStageRun(context.Background(), sr)

	compiled := &blueprint.Compiled{
		Worker: "foreman",
		Stages: map[string]blueprint.StageSpec{
			"review": {
				Name: "review", Worker: "review",
				To: []blueprint.Edge{
					{Index: 0, Target: "end", When: "The change is approved."},
					{Index: 1, Target: "fix", When: "Changes are requested."},
				},
			},
		},
	}

	if err := svc.svcTransitionEval(context.Background(), &wi, &sr, compiled, definition.Snapshot{}, "system:foreman"); err != nil {
		t.Fatalf("svcTransitionEval: %v", err)
	}
	if len(enq.recorded()) != 0 {
		t.Fatalf("expected 0 Foreman container dispatches via Decision 2 fast-path, got %d", len(enq.recorded()))
	}
	if wi.State != StateDone {
		t.Fatalf("expected work item to finish directly via Decision 2 fast-path, got state=%s", wi.State)
	}
	events, _, _ := store.ListEvents(context.Background(), wi.ID, 0, 50, "stage.decision_routed")
	if len(events) != 1 {
		t.Fatalf("expected stage.decision_routed event, got %d", len(events))
	}
}

func TestDecision2FastPathTransition_LowConfidenceFallsBackToForeman(t *testing.T) {
	store := newWIFStore()
	enq := &wifEnqueuer{}
	cli := testDecision2Client(t, func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(decision.CreateDecisionResponse{
			Answers: map[string]decision.Answer{
				"next_edge":      {Type: decision.QuestionTypeChoice, Choice: "edge_0", Confidence: 0.61},
				"clear_decision": {Type: decision.QuestionTypeNoul, Noul: 0.55, Confidence: 0.60},
			},
		})
	})

	svc := NewService(Config{
		Store:          store,
		Enqueuer:       enq,
		DecisionClient: cli,
	})

	wi := WorkItem{
		ID: "wi_d2_fallback", WorkspaceID: "ws_1", FactoryID: "fac_1",
		Title: "Ambiguous review", State: StateRunning, CurrentStage: "review",
		Result: map[string]any{}, SourceRef: map[string]any{},
	}
	store.items[wi.ID] = wi
	sr := StageRun{
		ID: "stgr_rev2", WorkItemID: wi.ID, Stage: "review", Worker: "review",
		Kind: KindStage, State: "completed", Attempt: 1,
		OutputJSON: map[string]any{"summary": "Maybe okay, not sure."},
	}
	_ = store.CreateStageRun(context.Background(), sr)

	compiled := &blueprint.Compiled{
		Worker: "foreman",
		Stages: map[string]blueprint.StageSpec{
			"review": {
				Name: "review", Worker: "review",
				To: []blueprint.Edge{
					{Index: 0, Target: "end", When: "The change is approved."},
					{Index: 1, Target: "fix", When: "Changes are requested."},
				},
			},
		},
	}

	if err := svc.svcTransitionEval(context.Background(), &wi, &sr, compiled, definition.Snapshot{}, "system:foreman"); err != nil {
		t.Fatalf("svcTransitionEval: %v", err)
	}
	if len(enq.recorded()) != 1 {
		t.Fatalf("expected low-confidence transition to fall back to Foreman dispatch (1), got %d", len(enq.recorded()))
	}
}

func TestDecision2GateWhen_ConfidentSkipVsFailClosedOpen(t *testing.T) {
	store := newWIFStore()
	enq := &wifEnqueuer{}
	skipCli := testDecision2Client(t, func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(decision.CreateDecisionResponse{
			Answers: map[string]decision.Answer{
				"open_gate": {Type: decision.QuestionTypeNoul, Noul: 0.03, Confidence: 0.98},
			},
		})
	})

	svc := NewService(Config{Store: store, Enqueuer: enq, DecisionClient: skipCli})
	wi := WorkItem{
		ID: "wi_d2_gate", WorkspaceID: "ws_1", FactoryID: "fac_1",
		Title: "Update README", State: StateRunning, CurrentStage: "fix",
		Result: map[string]any{}, SourceRef: map[string]any{},
	}
	store.items[wi.ID] = wi
	sr := StageRun{
		ID: "stgr_g1", WorkItemID: wi.ID, Stage: "fix", Worker: "implement",
		Kind: KindStage, State: "completed", Attempt: 1,
		OutputJSON: map[string]any{"summary": "Updated README typo only."},
	}
	_ = store.CreateStageRun(context.Background(), sr)

	compiled := &blueprint.Compiled{
		Worker:    "foreman",
		GateOrder: map[string][]string{"fix": {"security-gate"}},
		Stages: map[string]blueprint.StageSpec{
			"fix": {
				Name: "fix", Worker: "implement",
				Gates: []blueprint.GateSpec{{Name: "security-gate", When: "touches auth or billing", Prompt: "Approve?"}},
				To:    []blueprint.Edge{{Index: 0, Target: "end"}},
			},
		},
	}

	if err := svc.svcAfterStage(context.Background(), &wi, &sr, compiled, definition.Snapshot{}, "system:foreman"); err != nil {
		t.Fatalf("svcAfterStage: %v", err)
	}
	if len(enq.recorded()) != 0 {
		t.Fatalf("expected gate.when skip via Decision 2 without Foreman container, got %d dispatches", len(enq.recorded()))
	}
	if wi.State != StateDone {
		t.Fatalf("expected work item to advance to done after confident gate skip, got %s", wi.State)
	}
	gd, _ := store.LatestGateDecision(context.Background(), sr.ID, "security-gate")
	if gd == nil || gd.Decision != DecisionNotOpened {
		t.Fatalf("expected gate recorded as not_opened, got %+v", gd)
	}
}
