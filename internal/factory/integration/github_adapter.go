package integration

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// ErrUnsupportedEvent is returned when a provider event is not in the v1
// catalogue (§5.2, D1 gap).
var ErrUnsupportedEvent = errors.New("unsupported_event")

// GitHubAdapter normalizes GitHub webhook payloads into canonical events.
type GitHubAdapter struct {
	outbound *OutboundHTTP
	baseURL  string // default https://api.github.com, overridable in tests
}

func (a *GitHubAdapter) Source() string { return "github" }

func (a *GitHubAdapter) Verify(headers http.Header, rawBody []byte, secret []byte) bool {
	v, err := NewVerifier(SchemeGitHub, secret)
	if err != nil {
		return false
	}
	return v.Verify(headers, rawBody, nil) == nil
}

// Normalize maps GitHub payloads using payload shape (no network, no headers).
func (a *GitHubAdapter) Normalize(rawBody []byte) (Event, error) {
	return a.NormalizeWithEvent("", rawBody)
}

// NormalizeWithEvent accepts the X-GitHub-Event hint when available.
func (a *GitHubAdapter) NormalizeWithEvent(eventType string, rawBody []byte) (Event, error) {
	var obj map[string]any
	if err := json.Unmarshal(rawBody, &obj); err != nil {
		return Event{}, fmt.Errorf("%w: invalid json", ErrUnsupportedEvent)
	}
	action := jsonString(obj, "action")
	repo := jsonString(jsonMap(obj["repository"]), "full_name")
	sender := jsonMap(obj["sender"])
	deliveryID := jsonString(obj, "delivery_id")

	canonical := ""
	target := ""
	kind := ""
	number := 0
	merged := false

	pr := jsonMap(obj["pull_request"])
	issue := jsonMap(obj["issue"])
	review := jsonMap(obj["review"])
	wfr := jsonMap(obj["workflow_run"])
	checkSuite := jsonMap(obj["check_suite"])

	switch {
	case eventType == "ping" || (action == "" && jsonString(obj, "zen") != ""):
		canonical = "ping"
	case eventType == "push" || (pr == nil && issue == nil && wfr == nil && checkSuite == nil && obj["ref"] != nil && obj["sha"] != nil && action == ""):
		canonical = "push"
	case eventType == "status" || (obj["state"] != nil && obj["sha"] != nil && obj["context"] != nil && action == ""):
		canonical = "commit_status"
	case checkSuite != nil || eventType == "check_suite":
		if action == "completed" || action == "" {
			canonical = "check_suite_completed"
		}
	case wfr != nil || eventType == "workflow_run":
		if action == "completed" {
			canonical = "workflow_run_completed"
		}
	case pr != nil && review != nil || eventType == "pull_request_review":
		if action == "submitted" {
			canonical = "pull_request_review_submitted"
		}
		if pr == nil {
			pr = jsonMap(review["pull_request"])
		}
		target, number, kind = "pull_request", jsonInt(pr, "number"), "pr"
	case pr != nil || eventType == "pull_request":
		target, number, kind = "pull_request", jsonInt(pr, "number"), "pr"
		merged = boolValue(pr, "merged") || boolValue(obj, "merged")
		switch action {
		case "opened":
			canonical = "pull_request_opened"
		case "reopened":
			canonical = "pull_request_reopened"
		case "synchronize":
			canonical = "pull_request_synchronize"
		case "ready_for_review":
			canonical = "pull_request_ready_for_review"
		case "labeled":
			canonical = "pull_request_labeled"
		case "assigned":
			canonical = "pull_request_assigned"
		case "review_requested":
			canonical = "pull_request_review_requested"
		case "closed":
			// D19.7 / D7: merged=true and merged=false are distinct canonical events.
			if merged {
				canonical = "pull_request_merged"
			} else {
				canonical = "pull_request_closed"
			}
		}
	case issue != nil && obj["comment"] != nil || eventType == "issue_comment":
		target, number, kind = "issue", jsonInt(issue, "number"), "issue"
		if action == "created" {
			canonical = "issue_comment_created"
		}
	case issue != nil || eventType == "issues":
		target, number, kind = "issue", jsonInt(issue, "number"), "issue"
		switch action {
		case "opened":
			canonical = "issue_created"
		case "labeled":
			canonical = "issue_labeled"
		case "assigned":
			canonical = "issue_assigned"
		}
	}
	if canonical == "" || canonical == "ping" {
		return Event{
			Source: "github", Provider: "github", EventKind: "github." + canonical,
			Action: action, DeliveryID: deliveryID, Data: rawBody,
		}, nil
	}
	if repo == "" {
		return Event{}, fmt.Errorf("%w: github event %s missing repository.full_name", ErrUnsupportedEvent, canonical)
	}
	ev := Event{
		Source: "github", Provider: "github", EventKind: "github." + canonical,
		Action: action, DeliveryID: deliveryID, Data: rawBody, Merged: merged,
		Thread: &ReplyTarget{Source: "github", Kind: kind, Repo: repo, Number: number},
	}
	_ = target
	_ = sender
	return ev, nil
}

// Reply posts a redacted comment to the originating issue or PR (D19.9).
func (a *GitHubAdapter) Reply(ctx context.Context, t ReplyTarget, m OutboundMessage) (string, error) {
	if !isValidGithubRepo(t.Repo) || t.Number <= 0 {
		return "", fmt.Errorf("invalid github reply target: %+v", t)
	}
	token := resolveOutboundToken(ctx, a.outbound, t.WorkspaceID, "github", t.Repo, "AEGIS_GITHUB_TOKEN")
	if token == "" {
		return "", ErrOutboundUnconfigured
	}
	body, _ := RedactOutbound(m.Body)
	base := "https://api.github.com"
	if a.outbound != nil && a.outbound.BaseURL != "" {
		base = a.outbound.BaseURL
	}
	owner, name, ok := strings.Cut(t.Repo, "/")
	if !ok {
		return "", fmt.Errorf("invalid github reply target repo: %q", t.Repo)
	}
	u := fmt.Sprintf("%s/repos/%s/%s/issues/%d/comments", base, url.PathEscape(owner), url.PathEscape(name), t.Number)
	resp, err := a.outbound.Do(ctx, http.MethodPost, u, token, map[string]any{"body": body},
		"", "", m.Headers)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", &HTTPStatusError{Status: resp.StatusCode}
	}
	var out struct {
		HTMLURL string `json:"html_url"`
		ID      int64  `json:"id"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return "", err
	}
	if out.HTMLURL != "" {
		return out.HTMLURL, nil
	}
	return fmt.Sprintf("%d", out.ID), nil
}

func isValidGithubRepo(repo string) bool {
	parts := strings.Split(repo, "/")
	if len(parts) != 2 {
		return false
	}
	for _, part := range parts {
		if part == "" || part == "." || part == ".." {
			return false
		}
		for i := 0; i < len(part); i++ {
			c := part[i]
			ok := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_' || c == '.'
			if !ok {
				return false
			}
		}
	}
	return true
}

func boolValue(obj map[string]any, key string) bool {
	b, _ := obj[key].(bool)
	return b
}

func appendHeader(h http.Header, key, value string) http.Header {
	if h == nil {
		h = http.Header{}
	}
	h.Set(key, strings.TrimSpace(value))
	return h
}
