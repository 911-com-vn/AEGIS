package worker

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestClassifyPromptComplexityAndSovereignGuard(t *testing.T) {
	called := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called++
		_ = json.NewEncoder(w).Encode(map[string]any{"label": "hard", "confidence": 0.91})
	}))
	defer srv.Close()

	cli := &HTTPPromptClassifier{URL: srv.URL}
	res := ClassifyPromptComplexity(context.Background(), "fix typo", false, cli)
	if res.Source != "llm" || res.Label != "hard" || res.Confidence != 0.91 {
		t.Fatalf("unexpected llm result: %+v", res)
	}
	if called != 1 {
		t.Fatalf("expected 1 classifier call, got %d", called)
	}

	// Sovereign workspaces MUST never call an external classifier.
	sov := ClassifyPromptComplexity(context.Background(), "fix typo", true, cli)
	if sov.Source != "fallback" || sov.Label != "easy" || called != 1 {
		t.Fatalf("sovereign guard broken: res=%+v called=%d", sov, called)
	}
}
