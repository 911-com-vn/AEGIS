package intake

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/aegis/aegis/internal/decision"
	"github.com/aegis/aegis/internal/factory/workitem"
)

func TestDistinctFindingsInSameFileDoNotCollideAndDecision2DropsFalsePositive(t *testing.T) {
	const quote1 = "\tif artifacts != nil {"
	const quote2 = "\tif factories != nil {"
	sum := strings.Repeat("a", 64)
	checked := map[string]any{
		"commit": head,
		"files":  []any{"internal/router/artifact_comments_chat_routes.go"},
		"checks": []any{
			map[string]any{"id": workitem.QuoteID("internal/router/artifact_comments_chat_routes.go", quote1), "path": "internal/router/artifact_comments_chat_routes.go", "line": 344, "sha256": sum},
			map[string]any{"id": workitem.QuoteID("internal/router/artifact_comments_chat_routes.go", quote2), "path": "internal/router/artifact_comments_chat_routes.go", "line": 426, "sha256": sum},
		},
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(decision.CreateDecisionResponse{
			Answers: map[string]decision.Answer{
				"tp_0":  {Type: decision.QuestionTypeNoul, Noul: 0.94, Confidence: 0.94},
				"dup_0": {Type: decision.QuestionTypeNoul, Noul: 0.04, Confidence: 0.96},
				"sev_0": {Type: decision.QuestionTypeChoice, Choice: "medium", Confidence: 0.90},
				"tp_1":  {Type: decision.QuestionTypeNoul, Noul: 0.91, Confidence: 0.91},
				"dup_1": {Type: decision.QuestionTypeNoul, Noul: 0.05, Confidence: 0.95},
				"sev_1": {Type: decision.QuestionTypeChoice, Choice: "medium", Confidence: 0.89},
				"tp_2":  {Type: decision.QuestionTypeNoul, Noul: 0.03, Confidence: 0.97},
				"dup_2": {Type: decision.QuestionTypeNoul, Noul: 0.02, Confidence: 0.98},
				"sev_2": {Type: decision.QuestionTypeChoice, Choice: "low", Confidence: 0.95},
			},
		})
	}))
	defer srv.Close()

	in, st, c := setup(api{})
	st.settings.MaxOpenPRs = 10
	in.Decision = decision.NewClient(decision.Config{
		Enabled:       true,
		Endpoint:      srv.URL,
		APIKey:        "test-key",
		AllowLoopback: true,
	})

	f1 := map[string]any{
		"title": "Artifact comment creation skips nil ownership lookup",
		"body":  "POST /api/v1/artifacts/:id/comments falls open when lookup is nil.",
		"files": []any{"internal/router/artifact_comments_chat_routes.go"},
		"stage": "fix",
		"evidence": []any{map[string]any{"path": "internal/router/artifact_comments_chat_routes.go", "line": "344", "quote": quote1}},
	}
	f2 := map[string]any{
		"title": "Factory chat creation skips nil ownership lookup",
		"body":  "POST /api/v1/factories/:id/chats falls open when lookup is nil.",
		"files": []any{"internal/router/artifact_comments_chat_routes.go"},
		"stage": "fix",
		"evidence": []any{map[string]any{"path": "internal/router/artifact_comments_chat_routes.go", "line": "426", "quote": quote2}},
	}
	f3FalsePos := map[string]any{
		"title": "Harmless comment mentions secret",
		"body":  "Doc comment only.",
		"files": []any{"internal/router/artifact_comments_chat_routes.go"},
		"stage": "fix",
		"evidence": []any{map[string]any{"path": "internal/router/artifact_comments_chat_routes.go", "line": "344", "quote": quote1}},
	}

	got, err := in.Findings(t.Context(), st.f, workitem.WorkItem{ID: "wi_scan_samefile"}, map[string]any{
		"outputs":   map[string]any{"findings": []any{f1, f2, f3FalsePos}},
		"_evidence": checked,
	}, []string{"fix"})
	if err != nil {
		t.Fatalf("Findings err = %v", err)
	}
	if len(c.got) != 2 {
		t.Fatalf("expected 2 distinct items in same file (not collapsed) and 1 FP dropped, got %d items, outcomes=%+v", len(c.got), got)
	}
	if c.got[0].SourceRef["origin"] == c.got[1].SourceRef["origin"] {
		t.Fatalf("distinct findings in same file must have distinct origin hashes: %v", c.got[0].SourceRef["origin"])
	}
	if !strings.Contains(got[2].Dropped, "false positive") {
		t.Fatalf("expected finding 3 dropped as false positive, got %+v", got[2])
	}
}
