package integration

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// GitLabAdapter normalizes GitLab webhooks and replies via GitLab Notes API (D19.9 DLP).
type GitLabAdapter struct {
	outbound *OutboundHTTP
	baseURL  string
}

func (a *GitLabAdapter) Source() string { return "gitlab" }

func (a *GitLabAdapter) Verify(headers http.Header, _ []byte, secret []byte) bool {
	if len(secret) == 0 {
		return false
	}
	got := headers.Get("X-Gitlab-Token")
	return len(got) > 0 && subtle.ConstantTimeCompare([]byte(got), secret) == 1
}

func (a *GitLabAdapter) Normalize(rawBody []byte) (Event, error) {
	var obj map[string]any
	if err := json.Unmarshal(rawBody, &obj); err != nil {
		return Event{}, fmt.Errorf("%w: invalid json", ErrUnsupportedEvent)
	}
	kind := jsonString(obj, "object_kind")
	proj := jsonMap(obj["project"])
	repo := jsonString(proj, "path_with_namespace")
	attrs := jsonMap(obj["object_attributes"])
	ev := Event{
		Source:     "gitlab",
		Provider:   "gitlab",
		EventKind:  "gitlab." + firstNonEmpty(kind, "event"),
		Action:     jsonString(attrs, "action"),
		DeliveryID: jsonString(attrs, "id"),
		Data:       append(json.RawMessage(nil), rawBody...),
		Thread: &ReplyTarget{
			Source: "gitlab",
			Kind:   kind,
			Repo:   repo,
			Number: jsonInt(attrs, "iid"),
		},
	}
	return ev, nil
}

func (a *GitLabAdapter) Reply(ctx context.Context, t ReplyTarget, m OutboundMessage) (string, error) {
	tok := resolveOutboundToken(ctx, a.outbound, t.WorkspaceID, "gitlab", t.Repo, "AEGIS_GITLAB_TOKEN")
	if tok == "" {
		return "", ErrOutboundUnconfigured
	}
	base := strings.TrimRight(firstNonEmpty(a.baseURL, "https://gitlab.com"), "/")
	proj := url.PathEscape(t.Repo)
	resource := "issues"
	if t.Kind == "merge_request" || t.Kind == "pr" {
		resource = "merge_requests"
	}
	endpoint := fmt.Sprintf("%s/api/v4/projects/%s/%s/%d/notes", base, proj, resource, t.Number)
	resp, err := a.outbound.Do(ctx, http.MethodPost, endpoint, tok, map[string]any{"body": m.Body}, m.Headers[HeaderWorkItem], m.Headers[HeaderAuthorityChainHash], nil)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode >= 300 {
		return "", fmt.Errorf("gitlab reply http %d", resp.StatusCode)
	}
	return fmt.Sprintf("gitlab:%s:%d", t.Repo, t.Number), nil
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}
