package worker

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/aegis/aegis/internal/redact"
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

// A misbehaving or malicious classifier endpoint must not be able to exhaust
// gateway memory: the response body read is capped and oversized bodies fail closed.
func TestHTTPPromptClassifierRejectsOversizedResponseBody(t *testing.T) {
	const maxBody = 64 << 10

	oversized := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"label":"hard","confidence":0.9,"pad":"`))
		_, _ = w.Write([]byte(strings.Repeat("a", maxBody+1)))
		_, _ = w.Write([]byte(`"}`))
	}))
	defer oversized.Close()

	cli := &HTTPPromptClassifier{URL: oversized.URL}
	label, conf, err := cli.Classify(context.Background(), "fix bug", []string{"easy", "hard"})
	if err == nil {
		t.Fatalf("expected oversized classifier response to fail closed, got label=%q conf=%v", label, conf)
	}
	if !errors.Is(err, redact.ErrBodyTooLarge) {
		t.Fatalf("expected body_too_large error, got %v", err)
	}

	// A response just under the cap must still classify (no off-by-one rejection).
	fits := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"label":"hard","confidence":0.9,"pad":"`))
		_, _ = w.Write([]byte(strings.Repeat("a", maxBody-128)))
		_, _ = w.Write([]byte(`"}`))
	}))
	defer fits.Close()

	atCap := &HTTPPromptClassifier{URL: fits.URL}
	label, conf, err = atCap.Classify(context.Background(), "fix bug", []string{"easy", "hard"})
	if err != nil || label != "hard" || conf != 0.9 {
		t.Fatalf("response at the cap must still classify: label=%q conf=%v err=%v", label, conf, err)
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
