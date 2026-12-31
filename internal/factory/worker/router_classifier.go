package worker

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/aegis/aegis/internal/decision"
	"github.com/aegis/aegis/internal/redact"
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

func newClassifierHTTPClient(rawURL string, timeout time.Duration) (*http.Client, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return nil, fmt.Errorf("%w: invalid classifier url", redact.ErrSSRFBlocked)
	}
	if u.User != nil {
		return nil, fmt.Errorf("%w: userinfo forbidden in classifier url", redact.ErrSSRFBlocked)
	}
	var allowedLoopback []string
	if ip := net.ParseIP(u.Hostname()); ip != nil && ip.IsLoopback() {
		port := u.Port()
		if port == "" {
			if strings.EqualFold(u.Scheme, "https") {
				port = "443"
			} else {
				port = "80"
			}
		}
		allowedLoopback = []string{net.JoinHostPort(ip.String(), port)}
	}
	if timeout <= 0 {
		timeout = 500 * time.Millisecond
	}
	return redact.NewSSRFSafeHTTPClientWithAllowedLoopback(timeout, allowedLoopback), nil
}

// maxClassifierResponseBytes caps how much of a classifier HTTP response body is
// buffered (64 KiB). A misbehaving or malicious endpoint must not be able to
// exhaust gateway memory, so oversized bodies are rejected instead of decoded.
const maxClassifierResponseBytes = 64 << 10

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
	var resp *http.Response
	if cli == nil {
		hc, hcErr := newClassifierHTTPClient(c.URL, timeout)
		if hcErr != nil {
			return "", 0, hcErr
		}
		resp, err = redact.DoSensitiveHTTP(hc, req)
	} else {
		resp, err = cli.Do(req)
	}
	if err != nil {
		return "", 0, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", 0, fmt.Errorf("classifier http %d", resp.StatusCode)
	}
	body, err := redact.ReadBounded(resp.Body, maxClassifierResponseBytes)
	if err != nil {
		return "", 0, err
	}
	var out struct {
		Label      string  `json:"label"`
		Confidence float64 `json:"confidence"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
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

// Decision2PromptClassifier adapts *decision.Client (Google Gemini Decision 2)
// to PromptClassifier, evaluating complexity in ~150ms with zero output tokens.
type Decision2PromptClassifier struct {
	Client *decision.Client
}

func (c *Decision2PromptClassifier) Classify(ctx context.Context, prompt string, candidates []string) (string, float64, error) {
	if c == nil || c.Client == nil || !c.Client.Enabled() {
		return "", 0, decision.ErrDisabled
	}
	criteria := make(map[string]string, len(candidates))
	for _, opt := range candidates {
		o := strings.ToLower(strings.TrimSpace(opt))
		switch o {
		case "easy":
			criteria[o] = "Short, isolated, low-risk edit or documentation/copy fix."
		case "medium":
			criteria[o] = "Scoped single-package bugfix or feature with clear tests."
		case "hard":
			criteria[o] = "Cross-package refactor, schema migration, security/auth change, or architectural design."
		default:
			if o != "" {
				criteria[o] = o
			}
		}
	}
	resp, err := c.Client.EvaluateNamed(ctx, "prompt_classify", false, prompt, map[string]decision.Question{
		"complexity": decision.NewChoiceQuestion("Classify the engineering complexity of this task prompt.", criteria),
	})
	if err != nil {
		return "", 0, err
	}
	ans, ok := resp.Answers["complexity"]
	if !ok || strings.TrimSpace(ans.Choice) == "" {
		return "", 0, fmt.Errorf("decision2 returned empty complexity choice")
	}
	return strings.ToLower(strings.TrimSpace(ans.Choice)), ans.Confidence, nil
}
