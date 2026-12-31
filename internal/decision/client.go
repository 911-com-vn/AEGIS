package decision

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/aegis/aegis/internal/redact"
)

var (
	// ErrDisabled is returned when Gemini Decision 2 integration is not enabled or configured.
	ErrDisabled = errors.New("decision client disabled")
	// ErrSovereignBlocked is returned when a sovereign workspace forbids external AI calls.
	ErrSovereignBlocked = errors.New("external decision call blocked for sovereign workspace")
	// ErrPromptBlocked is returned when the API returns a non-empty prompt_feedback.block_reason.
	ErrPromptBlocked = errors.New("decision prompt blocked by input policy")
)

const (
	defaultTimeout       = 1500 * time.Millisecond
	maxResponseBodyBytes = 4 << 20 // 4 MiB bounded read
	maxInputChars        = 200_000 // stay well inside 262,144 token budget
	// $0.10 per 1M input tokens, zero output tokens.
	geminiDecision2USDPerToken = 0.10 / 1_000_000.0
)

// Config controls the Gemini Decision 2 client.
type Config struct {
	Enabled        bool
	Provider       string // "gemini" (default) | "vertex"
	Model          string // default "gemini-decision-2"
	Endpoint       string // defaults to DefaultGeminiEndpoint for provider="gemini"
	APIKey         string // Google AI Studio key or Vertex bearer token
	Timeout        time.Duration
	AllowLoopback  bool // for local tests only (never enabled by env in production)
	HTTPClient     *http.Client
}

// ConfigFromEnv builds Config from standard AEGIS environment variables.
// Enabled only when AEGIS_DECISION_ENABLED=1/true AND an API key is present.
func ConfigFromEnv() Config {
	enabledRaw := strings.ToLower(strings.TrimSpace(os.Getenv("AEGIS_DECISION_ENABLED")))
	enabled := enabledRaw == "1" || enabledRaw == "true" || enabledRaw == "yes"

	provider := strings.ToLower(strings.TrimSpace(os.Getenv("AEGIS_DECISION_PROVIDER")))
	if provider == "" {
		provider = "gemini"
	}
	model := strings.TrimSpace(os.Getenv("AEGIS_DECISION_MODEL"))
	if model == "" {
		model = DefaultModel
	}
	endpoint := strings.TrimSpace(os.Getenv("AEGIS_DECISION_ENDPOINT"))
	if endpoint == "" && provider == "gemini" {
		endpoint = DefaultGeminiEndpoint
	}
	apiKey := strings.TrimSpace(os.Getenv("AEGIS_GEMINI_API_KEY"))
	if apiKey == "" {
		apiKey = strings.TrimSpace(os.Getenv("GEMINI_API_KEY"))
	}
	timeout := defaultTimeout
	if rawMS := strings.TrimSpace(os.Getenv("AEGIS_DECISION_TIMEOUT_MS")); rawMS != "" {
		if ms, err := strconv.Atoi(rawMS); err == nil && ms >= 100 && ms <= 30_000 {
			timeout = time.Duration(ms) * time.Millisecond
		}
	}
	if apiKey == "" || endpoint == "" {
		enabled = false
	}
	return Config{
		Enabled:  enabled,
		Provider: provider,
		Model:    model,
		Endpoint: endpoint,
		APIKey:   apiKey,
		Timeout:  timeout,
	}
}

// Stats holds lock-free atomic telemetry counters for observability.
type Stats struct {
	Enabled          bool             `json:"enabled"`
	Provider         string           `json:"provider"`
	Model            string           `json:"model"`
	Requests         int64            `json:"requests"`
	Succeeded        int64            `json:"succeeded"`
	Fallbacks        int64            `json:"fallbacks"`
	SovereignBlocked int64            `json:"sovereign_blocked"`
	InputTokens      int64            `json:"input_tokens"`
	TotalMS          int64            `json:"total_ms"`
	AvgLatencyMS     float64          `json:"avg_latency_ms"`
	EstimatedUSD     float64          `json:"estimated_usd"`
	ByEvaluator      []EvaluatorStats `json:"by_evaluator"`
}

// Client is a stateless, SSRF-hardened client for Google Gemini Decision 2.
type Client struct {
	cfg Config

	requests         atomic.Int64
	succeeded        atomic.Int64
	fallbacks        atomic.Int64
	sovereignBlocked atomic.Int64
	inputTokens      atomic.Int64
	totalMS          atomic.Int64
	byEval           sync.Map // map[string]*evalCounters
	// trackedEvaluators counts the distinct keys stored in byEval, excluding
	// the overflow bucket, so getEvalCounters can cap cardinality lock-free.
	trackedEvaluators atomic.Int64

	obsMu    sync.RWMutex
	observer Observer
}

// NewClient constructs a Client; returns a valid client even when cfg.Enabled=false
// (Evaluate returns ErrDisabled so callers always follow a uniform fail-closed path).
func NewClient(cfg Config) *Client {
	if cfg.Model == "" {
		cfg.Model = DefaultModel
	}
	if cfg.Provider == "" {
		cfg.Provider = "gemini"
	}
	if cfg.Endpoint == "" && cfg.Provider == "gemini" {
		cfg.Endpoint = DefaultGeminiEndpoint
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = defaultTimeout
	}
	return &Client{cfg: cfg}
}

// Enabled reports whether outbound Decision 2 calls are active.
func (c *Client) Enabled() bool {
	return c != nil && c.cfg.Enabled && c.cfg.Endpoint != "" && c.cfg.APIKey != ""
}

// Model returns the configured decision model identifier.
func (c *Client) Model() string {
	if c == nil || c.cfg.Model == "" {
		return DefaultModel
	}
	return c.cfg.Model
}

// SnapshotStats returns atomic telemetry counters including per-evaluator breakdown.
func (c *Client) SnapshotStats() Stats {
	if c == nil {
		return Stats{Model: DefaultModel, Provider: "gemini", ByEvaluator: []EvaluatorStats{}}
	}
	succ := c.succeeded.Load()
	totMS := c.totalMS.Load()
	toks := c.inputTokens.Load()
	avg := 0.0
	if succ > 0 {
		avg = float64(totMS) / float64(succ)
	}
	return Stats{
		Enabled:          c.Enabled(),
		Provider:         c.cfg.Provider,
		Model:            c.Model(),
		Requests:         c.requests.Load(),
		Succeeded:        succ,
		Fallbacks:        c.fallbacks.Load(),
		SovereignBlocked: c.sovereignBlocked.Load(),
		InputTokens:      toks,
		TotalMS:          totMS,
		AvgLatencyMS:     avg,
		EstimatedUSD:     float64(toks) * geminiDecision2USDPerToken,
		ByEvaluator:      c.snapshotEvaluators(),
	}
}

func (c *Client) httpClientForEndpoint(rawURL string, timeout time.Duration) (*http.Client, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return nil, fmt.Errorf("%w: invalid decision endpoint url", redact.ErrSSRFBlocked)
	}
	if u.User != nil {
		return nil, fmt.Errorf("%w: userinfo forbidden in decision endpoint url", redact.ErrSSRFBlocked)
	}
	if c.cfg.HTTPClient != nil {
		return c.cfg.HTTPClient, nil
	}
	var allowedLoopback []string
	if c.cfg.AllowLoopback {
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
	}
	return redact.NewSSRFSafeHTTPClientWithAllowedLoopback(timeout, allowedLoopback), nil
}

func sanitizeInput(input any) any {
	s, ok := input.(string)
	if !ok {
		return input
	}
	if len(s) > maxInputChars {
		// maxInputChars is a byte budget, so slicing at it can cut a multi-byte
		// rune in half. Walk back to the start of the rune that straddles the
		// limit (at most utf8.UTFMax-1 bytes for valid UTF-8) so the request
		// payload never carries an incomplete rune.
		cut := maxInputChars
		for cut > 0 && !utf8.RuneStart(s[cut]) {
			cut--
		}
		s = s[:cut]
	}
	redacted, _ := redact.Redact(s)
	return redacted
}

// Evaluate executes a single batch of structured questions against Gemini Decision 2.
// Enforces sovereign workspace isolation, secret redaction, SSRF protection, and hard timeout.
func (c *Client) Evaluate(ctx context.Context, sovereign bool, input any, questions map[string]Question) (*CreateDecisionResponse, error) {
	return c.EvaluateNamed(ctx, "generic", sovereign, input, questions)
}

// EvaluateNamed executes Evaluate tagged with a low-cardinality evaluator name
// for Prometheus metrics and Admin Console telemetry breakdowns.
func (c *Client) EvaluateNamed(ctx context.Context, evaluator string, sovereign bool, input any, questions map[string]Question) (*CreateDecisionResponse, error) {
	evalName := normalizeEvaluatorName(evaluator)
	if sovereign {
		c.recordEvalFallback(evalName, "sovereign", 0)
		return nil, ErrSovereignBlocked
	}
	if !c.Enabled() {
		c.recordEvalFallback(evalName, "disabled", 0)
		return nil, ErrDisabled
	}
	if len(questions) == 0 {
		return nil, errors.New("decision request requires at least one question")
	}
	if len(questions) > MaxQuestionsPerRequest {
		return nil, fmt.Errorf("decision request exceeds %d questions (%d)", MaxQuestionsPerRequest, len(questions))
	}

	c.requests.Add(1)
	c.getEvalCounters(evalName).requests.Add(1)
	started := time.Now()

	reqBody := CreateDecisionRequest{
		Model:     c.Model(),
		Input:     sanitizeInput(input),
		Questions: questions,
	}
	payload, err := json.Marshal(reqBody)
	if err != nil {
		c.recordEvalFallback(evalName, "error", time.Since(started))
		return nil, err
	}

	cctx, cancel := context.WithTimeout(ctx, c.cfg.Timeout)
	defer cancel()

	hc, err := c.httpClientForEndpoint(c.cfg.Endpoint, c.cfg.Timeout)
	if err != nil {
		c.recordEvalFallback(evalName, "error", time.Since(started))
		return nil, err
	}

	req, err := http.NewRequestWithContext(cctx, http.MethodPost, c.cfg.Endpoint, bytes.NewReader(payload))
	if err != nil {
		c.recordEvalFallback(evalName, "error", time.Since(started))
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if c.cfg.Provider == "vertex" {
		req.Header.Set("Authorization", "Bearer "+c.cfg.APIKey)
	} else {
		req.Header.Set("x-goog-api-key", c.cfg.APIKey)
	}

	var resp *http.Response
	if c.cfg.HTTPClient != nil {
		resp, err = hc.Do(req)
	} else {
		resp, err = redact.DoSensitiveHTTP(hc, req)
	}
	if err != nil {
		c.recordEvalFallback(evalName, "error", time.Since(started))
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()

	bodyBytes, err := redact.ReadBounded(resp.Body, maxResponseBodyBytes)
	if err != nil {
		c.recordEvalFallback(evalName, "error", time.Since(started))
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		c.recordEvalFallback(evalName, "error", time.Since(started))
		return nil, fmt.Errorf("decision api http %d", resp.StatusCode)
	}

	var out CreateDecisionResponse
	if err := json.Unmarshal(bodyBytes, &out); err != nil {
		c.recordEvalFallback(evalName, "error", time.Since(started))
		return nil, fmt.Errorf("decode decision response: %w", err)
	}
	if out.PromptFeedback != nil && strings.TrimSpace(out.PromptFeedback.BlockReason) != "" {
		c.recordEvalFallback(evalName, "fallback", time.Since(started))
		return nil, fmt.Errorf("%w: %s", ErrPromptBlocked, out.PromptFeedback.BlockReason)
	}

	elapsed := time.Since(started)
	latMS := elapsed.Milliseconds()
	out.Model = c.Model()
	out.LatencyMS = latMS
	toks := out.Usage.EffectiveInputTokens()
	if toks > 0 {
		out.EstimatedCostUS = float64(toks) * geminiDecision2USDPerToken
	}

	c.recordEvalSuccess(evalName, elapsed, toks)
	return &out, nil
}
