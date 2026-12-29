package eval

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/aegis/aegis/internal/factory/definition"
)

type mapPageResolver struct {
	pages map[string]PinnedEvidenceDoc
}

func (m mapPageResolver) ResolvePinnedPage(_ context.Context, workspaceID string, cit PageCitation) (PinnedEvidenceDoc, error) {
	doc, ok := m.pages[workspaceID+":"+cit.Path]
	if !ok {
		return PinnedEvidenceDoc{Path: cit.Path, Revision: cit.Revision, Stale: true, Reason: "page_not_found"}, nil
	}
	if cit.Revision > 0 && doc.Revision != cit.Revision {
		return PinnedEvidenceDoc{Path: cit.Path, Revision: cit.Revision, Stale: true, Reason: "page_revision_changed"}, nil
	}
	if cit.SHA256 != "" && doc.SHA256 != cit.SHA256 {
		return PinnedEvidenceDoc{Path: cit.Path, Revision: cit.Revision, Stale: true, Reason: "page_sha256_mismatch"}, nil
	}
	return doc, nil
}

func TestGroundednessNeverFetchesAgentInternalURLs(t *testing.T) {
	var hits atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("secret-internal-metadata"))
	}))
	defer srv.Close()

	answer := "According to " + srv.URL + "/secret and http://169.254.169.254/latest/meta-data/ the token is XYZ."
	pre := PrecheckGroundedness(
		context.Background(),
		"ws_1",
		GroundednessConfig{RequireEvidence: true},
		answer,
		nil,
		nil,
	)
	if hits.Load() != 0 {
		t.Fatalf("SSRF violation: groundedness fetched agent-supplied URL %d times", hits.Load())
	}
	if pre.Passed {
		t.Fatalf("expected unsourced answer with internal URL to fail precheck")
	}
	if len(pre.BlockedAgentURLs) != 2 {
		t.Fatalf("expected 2 blocked internal URLs, got %v", pre.BlockedAgentURLs)
	}
}

func TestGroundednessDetectsRevisionDriftAndToolFailure(t *testing.T) {
	res := mapPageResolver{
		pages: map[string]PinnedEvidenceDoc{
			"ws_1:runbooks/deploy.md": {
				Path:     "runbooks/deploy.md",
				Revision: 2,
				SHA256:   "sha_v2",
				Content:  "# Deploy\nRun migrations before restart.\n",
			},
		},
	}

	// Citing stale revision 1 must fail precheck.
	outStale := map[string]any{
		"citations": []any{
			map[string]any{"path": "runbooks/deploy.md", "revision": 1, "sha256": "sha_v1"},
		},
	}
	preStale := PrecheckGroundedness(context.Background(), "ws_1", GroundednessConfig{RequireEvidence: true}, "Run migrations.", outStale, res)
	if preStale.Passed || preStale.ErrorCode != "evidence_revision_changed" {
		t.Fatalf("expected evidence_revision_changed, got %+v", preStale)
	}

	// Citing current revision 2 + failed tool call passes precheck and marks tool as failed.
	outCurrent := map[string]any{
		"citations": []any{
			map[string]any{"path": "runbooks/deploy.md", "revision": 2, "sha256": "sha_v2"},
		},
		"tools": []any{
			map[string]any{"tool": "deploy_service", "arguments": map[string]any{"env": "prod"}, "error": "permission denied"},
		},
	}
	preOK := PrecheckGroundedness(
		context.Background(),
		"ws_1",
		GroundednessConfig{RequireEvidence: true, RequiredTerms: []string{"migrations"}, IncludeToolResults: []string{"deploy_service"}},
		"Run migrations before restart.",
		outCurrent,
		res,
	)
	if !preOK.Passed {
		t.Fatalf("expected precheck pass, got %+v", preOK)
	}
	if len(preOK.ToolOutcomes) != 1 || preOK.ToolOutcomes[0].Status != "failed" {
		t.Fatalf("expected failed tool outcome, got %+v", preOK.ToolOutcomes)
	}
}

type captureJudge struct {
	calls  int
	prompt JudgePrompt
	raw    string
}

type stubDefSource struct {
	snaps map[string]definition.Snapshot
}

func (m *stubDefSource) Snapshot(_ context.Context, id string) (definition.Snapshot, error) {
	s, ok := m.snaps[id]
	if !ok {
		return definition.Snapshot{}, ErrNotFound
	}
	return s, nil
}

func (c *captureJudge) Call(_ context.Context, _ JudgeSpec, p JudgePrompt) (JudgeOutput, error) {
	c.calls++
	c.prompt = p
	return JudgeOutput{RawContent: c.raw, InputTokens: 100, OutputTokens: 20}, nil
}

func TestGroundednessScorerEndToEndClaimAndEvaluate(t *testing.T) {
	store := NewMemoryStore()
	files := append(fixtureFiles(t, "valid"), definition.File{
		Path: "scorers/grounded/scorer.md",
		Content: `---
name: Groundedness
description: Checks grounding against pinned doc pages
stages:
  - implement
output: classification
labels:
  - value: grounded
    score: 1.0
    description: Supported by pinned evidence
  - value: ungrounded
    score: 0.0
    description: Unsupported or stale claims
passingScore: 1.0
samplingRate: 100
x-aegis:
  judge:
    provider: anthropic
    model: claude-haiku-4-5
    route: judge-default
  evaluator:
    mode: groundedness
    groundedness:
      require_evidence: true
      required_terms:
        - migrations
---
Check every factual claim against the pinned pages.
`,
	})
	snap := definition.Snapshot{
		ID:          "fdef_01ARZ3NDEKTSV4RRFFQ69G5FAV",
		FactoryID:   "fac_01ARZ3NDEKTSV4RRFFQ69G5FAV",
		WorkspaceID: "ws_f18",
		Files:       files,
	}

	env := append(validEnv(), "AEGIS_TEST_JUDGE_KEY=test-key")
	if def, diags := ValidateSnapshotWithEnv(snap, definition.Options{Stored: true}, env); def == nil {
		t.Fatalf("ValidateSnapshotWithEnv failed: %+v", diags)
	} else if sc, ok := def.Scorers["grounded"]; !ok || !sc.Enabled {
		t.Fatalf("grounded scorer not enabled: ok=%v sc=%+v diags=%+v", ok, sc, diags)
	}
	judge := &captureJudge{raw: `{"classification":"grounded","reasoning":"All claims verified against rev 2"}`}
	resolver := mapPageResolver{
		pages: map[string]PinnedEvidenceDoc{
			"ws_f18:runbooks/deploy.md": {
				Path:     "runbooks/deploy.md",
				Revision: 2,
				SHA256:   "sha_v2",
				Content:  "# Deploy\nAlways run migrations before restarting gatewayd.\n",
			},
		},
	}

	svc := NewService(Config{
		Store:        store,
		Definitions:  &stubDefSource{snaps: map[string]definition.Snapshot{snap.ID: snap}},
		Judge:        judge,
		PageEvidence: resolver,
		Env:          env,
	})

	// Case 1: Unsourced claim fails at precheck with 0 LLM judge calls.
	if err := svc.OnRunTerminal(context.Background(), RunTerminalEvent{
		WorkspaceID: "ws_f18", FactoryID: snap.FactoryID, DefinitionSnapshotID: snap.ID,
		WorkItemID: "wi_1", RunID: "run_unsourced", Stage: "implement",
		State: "completed", OutputText: "Just restart gatewayd without checking.",
	}); err != nil {
		t.Fatalf("OnRunTerminal unsourced: %v", err)
	}
	rows, err := store.ListScorerResults(context.Background(), ScorerResultFilter{FactoryID: snap.FactoryID, RunID: "run_unsourced"})
	if err != nil {
		t.Fatalf("ListScorerResults: %v", err)
	}
	var groundedID1 string
	for _, r := range rows {
		if r.ScorerSlug == "grounded" {
			groundedID1 = r.ID
		}
	}
	if groundedID1 == "" {
		t.Fatalf("grounded scorer result not queued; rows=%+v", rows)
	}
	if _, err := svc.ClaimAndEvaluate(context.Background(), groundedID1); err != nil {
		t.Fatalf("ClaimAndEvaluate unsourced: %v", err)
	}
	got1, _ := store.GetScorerResult(context.Background(), groundedID1)
	if got1.Status != ScorerSucceeded || got1.Passed == nil || *got1.Passed || judge.calls != 0 {
		t.Fatalf("expected zero-cost groundedness fail, got status=%s passed=%v calls=%d reasoning=%q", got1.Status, got1.Passed, judge.calls, got1.Reasoning)
	}

	// Case 2: Grounded answer with pinned citation invokes judge with nonce-fenced evidence.
	payloadJSON, _ := json.Marshal(map[string]any{
		"answer": "Always run migrations before restarting gatewayd.",
		"citations": []map[string]any{
			{"path": "runbooks/deploy.md", "revision": 2, "sha256": "sha_v2"},
		},
	})
	if err := svc.OnRunTerminal(context.Background(), RunTerminalEvent{
		WorkspaceID: "ws_f18", FactoryID: snap.FactoryID, DefinitionSnapshotID: snap.ID,
		WorkItemID: "wi_2", RunID: "run_grounded", Stage: "implement",
		State: "completed", OutputText: string(payloadJSON),
	}); err != nil {
		t.Fatalf("OnRunTerminal grounded: %v", err)
	}
	rows2, _ := store.ListScorerResults(context.Background(), ScorerResultFilter{FactoryID: snap.FactoryID, RunID: "run_grounded"})
	var groundedID2 string
	for _, r := range rows2 {
		if r.ScorerSlug == "grounded" {
			groundedID2 = r.ID
		}
	}
	if groundedID2 == "" {
		t.Fatalf("expected grounded scorer result for run_grounded, got %+v", rows2)
	}
	if _, err := svc.ClaimAndEvaluate(context.Background(), groundedID2); err != nil {
		t.Fatalf("ClaimAndEvaluate grounded: %v", err)
	}
	got2, _ := store.GetScorerResult(context.Background(), groundedID2)
	if got2.Status != ScorerSucceeded || got2.Passed == nil || !*got2.Passed || judge.calls != 1 {
		t.Fatalf("expected grounded pass with 1 judge call, got status=%s passed=%v calls=%d", got2.Status, got2.Passed, judge.calls)
	}
	if !strings.Contains(judge.prompt.User, "runbooks/deploy.md") || !strings.Contains(judge.prompt.System, "A failed tool establishes a failed attempt only") {
		t.Fatalf("groundedness prompt missing pinned evidence or tool rule")
	}
}
