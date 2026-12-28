package worker

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"
)

// PromptClassifier classifies a prompt into a complexity label (easy|medium|hard)
// for F17 router evaluation (L11).
type PromptClassifier interface {
	Classify(ctx context.Context, prompt string, candidates []string) (label string, confidence float64, err error)
}

// ClassifierResult captures the classification label, confidence, and source.
type ClassifierResult struct {
	Label      string  `json:"label"`
	Confidence float64 `json:"confidence"`
	Source     string  `json:"source"` // "llm" | "fallback"
}

var defaultClassifierHTTPClient = &http.Client{
	Transport: &http.Transport{
		MaxIdleConns:        64,
		MaxIdleConnsPerHost: 16,
		IdleConnTimeout:     90 * time.Second,
	},
	CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	},
}

// HTTPPromptClassifier calls an OpenAI-compatible or lightweight JSON classifier
// endpoint with a strict timeout.
type HTTPPromptClassifier struct {
	URL     string
	APIKey  string
	Timeout time.Duration
	Client  *http.Client
}

// NewHTTPPromptClassifierFromEnv builds a classifier when AEGIS_ROUTER_CLASSIFIER_URL
// is configured; returns nil otherwise so callers use deterministic fallback.
func NewHTTPPromptClassifierFromEnv() *HTTPPromptClassifier {
	u := strings.TrimSpace(os.Getenv("AEGIS_ROUTER_CLASSIFIER_URL"))
	if u == "" {
		return nil
	}
	return &HTTPPromptClassifier{
		URL:     u,
		APIKey:  strings.TrimSpace(os.Getenv("AEGIS_ROUTER_CLASSIFIER_API_KEY")),
		Timeout: 500 * time.Millisecond,
	}
}

func (c *HTTPPromptClassifier) Classify(ctx context.Context, prompt string, candidates []string) (string, float64, error) {
	if c == nil || c.URL == "" {
		return "", 0, fmt.Errorf("classifier URL not configured")
	}
	timeout := c.Timeout
	if timeout <= 0 {
		timeout = 500 * time.Millisecond
	}
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	payload, err := json.Marshal(map[string]any{
		"prompt":     prompt,
		"candidates": candidates,
	})
	if err != nil {
		return "", 0, err
	}
	req, err := http.NewRequestWithContext(cctx, http.MethodPost, c.URL, bytes.NewReader(payload))
	if err != nil {
		return "", 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	if c.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.APIKey)
	}
	cli := c.Client
	if cli == nil {
		cli = defaultClassifierHTTPClient
	}
	resp, err := cli.Do(req)
	if err != nil {
		return "", 0, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", 0, fmt.Errorf("classifier http %d", resp.StatusCode)
	}
	var out struct {
		Label      string  `json:"label"`
		Confidence float64 `json:"confidence"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return "", 0, err
	}
	lbl := strings.ToLower(strings.TrimSpace(out.Label))
	if lbl == "" {
		return "", 0, fmt.Errorf("classifier returned empty label")
	}
	return lbl, out.Confidence, nil
}

// ClassifyPromptComplexity runs classifier when allowed (never calls external
// classifiers for sovereign workspaces) and falls back deterministically.
func ClassifyPromptComplexity(ctx context.Context, prompt string, sovereign bool, classifier PromptClassifier) ClassifierResult {
	if !sovereign && classifier != nil {
		if lbl, conf, err := classifier.Classify(ctx, prompt, []string{"easy", "medium", "hard"}); err == nil {
			switch lbl {
			case "easy", "medium", "hard":
				return ClassifierResult{Label: lbl, Confidence: conf, Source: "llm"}
			}
		}
	}
	return ClassifierResult{Label: deterministicComplexity(prompt), Confidence: 1.0, Source: "fallback"}
}

func deterministicComplexity(prompt string) string {
	p := strings.ToLower(strings.TrimSpace(prompt))
	if len(p) > 800 || strings.Contains(p, "architect") || strings.Contains(p, "migration") || strings.Contains(p, "refactor") || strings.Contains(p, "security") {
		return "hard"
	}
	if len(p) < 120 {
		return "easy"
	}
	return "medium"
}
