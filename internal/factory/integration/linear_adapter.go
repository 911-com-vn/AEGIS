package integration

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
)

// LinearAdapter maps Linear webhooks (type: Issue | Comment + action) to
// canonical events (§5.2).
type LinearAdapter struct {
	outbound *OutboundHTTP
	baseURL  string
}

func (a *LinearAdapter) Source() string { return "linear" }

func (a *LinearAdapter) Verify(headers http.Header, rawBody []byte, secret []byte) bool {
	v, err := NewVerifier(SchemeLinear, secret)
	if err != nil {
		return false
	}
	return v.Verify(headers, rawBody, nil) == nil
}

func (a *LinearAdapter) Normalize(rawBody []byte) (Event, error) {
	var obj map[string]any
	if err := json.Unmarshal(rawBody, &obj); err != nil {
		return Event{}, fmt.Errorf("%w: invalid json", ErrUnsupportedEvent)
	}
	typ := jsonString(obj, "type")
	action := jsonString(obj, "action")
	deliveryID := jsonString(obj, "webhookId")
	if deliveryID == "" {
		deliveryID = jsonString(obj, "id")
	}
	data := jsonMap(obj["data"])
	issue := jsonMap(data["issue"])
	comment := jsonMap(data["comment"])
	canonical := ""
	targetKind := "issue"
	issueID := jsonString(issue, "id")
	if issueID == "" {
		issueID = jsonString(obj, "issueId")
	}
	teamID := jsonString(issue, "teamId")

	switch typ {
	case "Issue":
		switch action {
		case "create", "created":
			canonical = "issue_created"
		case "update", "updated":
			if _, ok := data["labelIds"]; ok {
				canonical = "issue_labeled"
			} else if _, ok := data["assigneeId"]; ok {
				canonical = "issue_assigned"
			} else if _, ok := data["stateId"]; ok {
				canonical = "issue_state_changed"
			}
		case "label":
			canonical = "issue_labeled"
		case "assign":
			canonical = "issue_assigned"
		case "state":
			canonical = "issue_state_changed"
		}
	case "Comment":
		canonical = "comment_created"
		targetKind = "comment"
		if issueID == "" {
			issueID = jsonString(comment, "issueId")
		}
	case "AgentSession":
		canonical = "agent_session_created"
		targetKind = "issue"
	}
	if canonical == "" {
		return Event{}, fmt.Errorf("%w: linear type=%s action=%s", ErrUnsupportedEvent, typ, action)
	}
	return Event{
		Source: "linear", Provider: "linear", EventKind: "linear." + canonical,
		Action: action, DeliveryID: deliveryID, Data: rawBody,
		Thread: &ReplyTarget{
			Source: "linear", Kind: targetKind, IssueID: issueID, TeamID: teamID,
		},
	}, nil
}

// Reply posts a redacted Linear comment on the originating issue.
func (a *LinearAdapter) Reply(ctx context.Context, t ReplyTarget, m OutboundMessage) (string, error) {
	if t.IssueID == "" {
		return "", fmt.Errorf("invalid linear reply target: %+v", t)
	}
	token := resolveOutboundToken(ctx, a.outbound, t.WorkspaceID, "linear", t.TeamID, "AEGIS_LINEAR_API_KEY")
	if token == "" {
		return "", ErrOutboundUnconfigured
	}
	body, _ := RedactOutbound(m.Body)
	base := "https://api.linear.app/graphql"
	if a.outbound != nil && a.outbound.BaseURL != "" {
		base = a.outbound.BaseURL
	}
	query := `mutation CommentCreate($issueId: String!, $body: String!) { commentCreate(input: { issueId: $issueId, body: $body }) { success comment { id } } }`
	resp, err := a.outbound.Do(ctx, http.MethodPost, base, token,
		map[string]any{"query": query, "variables": map[string]any{"issueId": t.IssueID, "body": body}},
		"", "", m.Headers)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", &HTTPStatusError{Status: resp.StatusCode}
	}
	var out struct {
		Data struct {
			CommentCreate struct {
				Success bool `json:"success"`
				Comment struct {
					ID string `json:"id"`
				} `json:"comment"`
			} `json:"commentCreate"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return "", err
	}
	if !out.Data.CommentCreate.Success {
		return "", fmt.Errorf("linear reply rejected")
	}
	return out.Data.CommentCreate.Comment.ID, nil
}
