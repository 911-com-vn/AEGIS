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

func TestHTTPPromptClassifierRefusesRedirectsAndBlocksSSRF(t *testing.T) {
	targetHit := false
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targetHit = true
		_ = json.NewEncoder(w).Encode(map[string]any{"label": "hard", "confidence": 0.99})
	}))
	defer target.Close()

	redir := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusTemporaryRedirect)
	}))
	defer redir.Close()

	cli := &HTTPPromptClassifier{URL: redir.URL, APIKey: "sk-secret-classifier-key"}
	if _, _, err := cli.Classify(context.Background(), "fix bug", []string{"easy", "hard"}); err == nil {
		t.Fatal("expected redirect response to fail closed")
	}
	if targetHit {
		t.Fatal("classifier followed redirect and leaked bearer token")
	}

	ssrf := &HTTPPromptClassifier{URL: "http://169.254.169.254/latest/meta-data/"}
	if _, _, err := ssrf.Classify(context.Background(), "fix bug", []string{"easy"}); err == nil {
		t.Fatal("expected SSRF metadata URL to be blocked")
	}

	userinfo := &HTTPPromptClassifier{URL: "http://user:pass@127.0.0.1:8080/classify"}
	if _, _, err := userinfo.Classify(context.Background(), "fix bug", []string{"easy"}); err == nil {
		t.Fatal("expected URL with userinfo to be blocked")
	}
}
