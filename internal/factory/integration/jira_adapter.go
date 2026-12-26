package integration

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
)

// JiraAdapter handles Jira Cloud webhooks and issue comment replies (D19.9 DLP).
type JiraAdapter struct {
	outbound *OutboundHTTP
	baseURL  string
}

func (a *JiraAdapter) Source() string { return "jira" }

func (a *JiraAdapter) Verify(headers http.Header, rawBody []byte, secret []byte) bool {
	if len(secret) == 0 {
		return false
	}
	sig := strings.TrimPrefix(strings.TrimSpace(headers.Get("X-Hub-Signature")), "sha256=")
	if sig == "" {
		return false
	}
	mac := hmac.New(sha256.New, secret)
	_, _ = mac.Write(rawBody)
	want := hex.EncodeToString(mac.Sum(nil))
	return hmac.Equal([]byte(strings.ToLower(sig)), []byte(want))
}

func (a *JiraAdapter) Normalize(rawBody []byte) (Event, error) {
	var obj map[string]any
	if err := json.Unmarshal(rawBody, &obj); err != nil {
		return Event{}, fmt.Errorf("%w: invalid json", ErrUnsupportedEvent)
	}
	issue := jsonMap(obj["issue"])
	evKind := strings.TrimPrefix(jsonString(obj, "webhookEvent"), "jira:")
	return Event{
		Source:     "jira",
		Provider:   "jira",
		EventKind:  "jira." + firstNonEmpty(evKind, "event"),
		DeliveryID: jsonString(obj, "timestamp"),
		Data:       append(json.RawMessage(nil), rawBody...),
		Thread: &ReplyTarget{
			Source:  "jira",
			Kind:    "issue",
			IssueID: jsonString(issue, "key"),
		},
	}, nil
}

func (a *JiraAdapter) Reply(ctx context.Context, t ReplyTarget, m OutboundMessage) (string, error) {
	tok := resolveOutboundToken(ctx, a.outbound, t.WorkspaceID, "jira", t.IssueID, "AEGIS_JIRA_TOKEN")
	base := strings.TrimRight(firstNonEmpty(a.baseURL, envToken("AEGIS_JIRA_BASE_URL")), "/")
	if tok == "" || base == "" {
		return "", ErrOutboundUnconfigured
	}
	endpoint := fmt.Sprintf("%s/rest/api/3/issue/%s/comment", base, t.IssueID)
	body := map[string]any{
		"body": map[string]any{
			"type":    "doc",
			"version": 1,
			"content": []any{
				map[string]any{
					"type":    "paragraph",
					"content": []any{map[string]any{"type": "text", "text": m.Body}},
				},
			},
		},
	}
	resp, err := a.outbound.Do(ctx, http.MethodPost, endpoint, tok, body, m.Headers[HeaderWorkItem], m.Headers[HeaderAuthorityChainHash], nil)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode >= 300 {
		return "", fmt.Errorf("jira reply http %d", resp.StatusCode)
	}
	return "jira:" + t.IssueID, nil
}
