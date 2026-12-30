// Package github provides the outbound GitHub REST client used by F19 replies
// and F20 self-improvement definition PRs. Every call passes through
// internal/redact and attaches work-item attribution headers (D19.9).
// There is deliberately NO merge API here: merge authority stays with the repo
// and its branch protection (D7 / R21).
package github

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/aegis/aegis/internal/redact"
)

const (
	HeaderWorkItem           = "X-AEGIS-Work-Item"
	HeaderAuthorityChainHash = "X-AEGIS-Authority-Chain-Hash"
)

// Transport is the narrow HTTP seam for tests.
type Transport interface {
	Do(*http.Request) (*http.Response, error)
}

// Client talks to the GitHub REST API with a static token (v1; GitHub App
// installation tokens are a later follow-up).
type Client struct {
	BaseURL       string
	Token         string
	TokenProvider func(ctx context.Context) (string, error)
	Transport     Transport
	Timeout       time.Duration
}

// NewClient reads AEGIS_GITHUB_TOKEN; an empty token fails closed on use.
func NewClient() *Client {
	return &Client{
		BaseURL: "https://api.github.com",
		Token:   os.Getenv("AEGIS_GITHUB_TOKEN"),
		Timeout: 10 * time.Second,
	}
}

// newSafeGitHubHTTPClient builds an SSRF-safe, redirect-disabled HTTP client
// for outbound GitHub calls. If baseURL explicitly targets a loopback IP
// literal (e.g. an httptest or operator-configured E2E stub), only that exact
// host:port is permitted; redirects are unconditionally refused.
func newSafeGitHubHTTPClient(baseURL string, timeout time.Duration) (*http.Client, error) {
	u, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return nil, fmt.Errorf("%w: invalid github base url", redact.ErrSSRFBlocked)
	}
	if u.User != nil {
		return nil, fmt.Errorf("%w: userinfo forbidden in github base url", redact.ErrSSRFBlocked)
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
		timeout = 10 * time.Second
	}
	return redact.NewSSRFSafeHTTPClientWithAllowedLoopback(timeout, allowedLoopback), nil
}

type rawBodyKey struct{}

// withoutRedaction sends the body of the next call unchanged.
func withoutRedaction(ctx context.Context) context.Context {
	return context.WithValue(ctx, rawBodyKey{}, true)
}

func (c *Client) do(ctx context.Context, method, path string, body any, workItemID, authorityChain string) ([]byte, int, error) {
	resp, err := c.send(ctx, method, path, body, workItemID, authorityChain)
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = resp.Body.Close() }()
	out, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	return out, resp.StatusCode, err
}

func (c *Client) send(ctx context.Context, method, path string, body any, workItemID, authorityChain string) (*http.Response, error) {
	tok := c.Token
	if c.TokenProvider != nil {
		var err error
		tok, err = c.TokenProvider(ctx)
		if err != nil {
			return nil, err
		}
	}
	if tok == "" {
		return nil, fmt.Errorf("github outbound token not configured")
	}
	base := c.BaseURL
	if base == "" {
		base = "https://api.github.com"
	}
	var payload []byte
	if body != nil {
		var err error
		if payload, err = json.Marshal(body); err != nil {
			return nil, err
		}
	}
	// D19.9: redact PII/secrets in string fields of the outbound JSON body.
	var generic any
	if raw, _ := ctx.Value(rawBodyKey{}).(bool); !raw && json.Unmarshal(payload, &generic) == nil {
		payload, _ = json.Marshal(redactValue(generic))
	}
	req, err := http.NewRequestWithContext(ctx, method, base+path, bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(HeaderWorkItem, workItemID)
	chainHash := sha256.Sum256([]byte(authorityChain))
	req.Header.Set(HeaderAuthorityChainHash, hex.EncodeToString(chainHash[:]))
	if c.Transport != nil {
		return c.Transport.Do(req)
	}
	hc, err := newSafeGitHubHTTPClient(base, c.Timeout)
	if err != nil {
		return nil, err
	}
	return redact.DoSensitiveHTTP(hc, req)
}

func redactValue(v any) any {
	switch t := v.(type) {
	case string:
		clean, _ := redact.Redact(t)
		return clean
	case []any:
		out := make([]any, len(t))
		for i, item := range t {
			out[i] = redactValue(item)
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, item := range t {
			out[k] = redactValue(item)
		}
		return out
	default:
		return v
	}
}

func checkStatus(status int, body []byte) error {
	if status >= 200 && status < 300 {
		return nil
	}
	return fmt.Errorf("github api http %d: %s", status, string(body))
}

// CreatePullRequest opens a PR (never merges it).
func (c *Client) CreatePullRequest(ctx context.Context, repo, title, head, base, body, workItemID, chain string) (map[string]any, error) {
	raw, status, err := c.do(ctx, http.MethodPost, "/repos/"+repo+"/pulls", map[string]any{
		"title": title, "head": head, "base": base, "body": body,
	}, workItemID, chain)
	if err != nil {
		return nil, err
	}
	if err := checkStatus(status, raw); err != nil {
		return nil, err
	}
	var out map[string]any
	return out, json.Unmarshal(raw, &out)
}

// RequestReviewers requests reviewers on an existing PR.
func (c *Client) RequestReviewers(ctx context.Context, repo string, number int, reviewers []string, workItemID, chain string) error {
	raw, status, err := c.do(ctx, http.MethodPost, fmt.Sprintf("/repos/%s/pulls/%d/requested_reviewers", repo, number),
		map[string]any{"reviewers": reviewers}, workItemID, chain)
	if err != nil {
		return err
	}
	return checkStatus(status, raw)
}

// CreateBranch creates ref from the given SHA.
func (c *Client) CreateBranch(ctx context.Context, repo, branch, fromSHA, workItemID, chain string) error {
	raw, status, err := c.do(ctx, http.MethodPost, "/repos/"+repo+"/git/refs", map[string]any{
		"ref": "refs/heads/" + branch, "sha": fromSHA,
	}, workItemID, chain)
	if err != nil {
		return err
	}
	return checkStatus(status, raw)
}

// CommitFile creates or updates one file on a branch via the Contents API.
func (c *Client) CommitFile(ctx context.Context, repo, branch, path, message, contentBase64, sha, workItemID, chain string) (map[string]any, error) {
	payload := map[string]any{
		"message": message, "content": contentBase64, "branch": branch,
	}
	if sha != "" {
		payload["sha"] = sha
	}
	raw, status, err := c.do(ctx, http.MethodPut, "/repos/"+repo+"/contents/"+path, payload, workItemID, chain)
	if err != nil {
		return nil, err
	}
	if err := checkStatus(status, raw); err != nil {
		return nil, err
	}
	var out map[string]any
	return out, json.Unmarshal(raw, &out)
}

// CreateComment posts a comment on an issue or PR.
func (c *Client) CreateComment(ctx context.Context, repo string, number int, body, workItemID, chain string) (string, error) {
	raw, status, err := c.do(ctx, http.MethodPost, fmt.Sprintf("/repos/%s/issues/%d/comments", repo, number),
		map[string]any{"body": body}, workItemID, chain)
	if err != nil {
		return "", err
	}
	if err := checkStatus(status, raw); err != nil {
		return "", err
	}
	var out struct {
		HTMLURL string `json:"html_url"`
	}
	_ = json.Unmarshal(raw, &out)
	return out.HTMLURL, nil
}
