package integration

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
)

// SlackAdapter maps Slack events to canonical events (§5.2).
type SlackAdapter struct {
	outbound *OutboundHTTP
	baseURL  string
}

func (a *SlackAdapter) Source() string { return "slack" }

func (a *SlackAdapter) Verify(headers http.Header, rawBody []byte, secret []byte) bool {
	v, err := NewVerifier(SchemeSlack, secret)
	if err != nil {
		return false
	}
	return v.Verify(headers, rawBody, nil) == nil
}

func (a *SlackAdapter) Normalize(rawBody []byte) (Event, error) {
	var obj map[string]any
	if err := json.Unmarshal(rawBody, &obj); err != nil {
		return Event{}, fmt.Errorf("%w: invalid json", ErrUnsupportedEvent)
	}
	deliveryID := jsonString(obj, "event_id")
	if deliveryID == "" {
		deliveryID = jsonString(obj, "id")
	}
	ev := jsonMap(obj["event"])
	typ := jsonString(ev, "type")
	canonical := ""
	switch typ {
	case "app_mention":
		canonical = "app_mentioned"
	case "message":
		if jsonString(ev, "channel_type") == "im" || jsonString(ev, "bot_id") == "" && jsonString(ev, "channel") == "" {
			canonical = "message_dm"
		} else {
			canonical = "message_channel"
		}
		if _, ok := ev["thread_ts"]; ok {
			canonical = "message_channel"
		}
	case "reaction_added":
		canonical = "reaction_added"
	case "member_joined_channel":
		canonical = "member_joined_channel"
	case "url_verification":
		return Event{
			Source: "slack", Provider: "slack", EventKind: "slack.url_verification",
			DeliveryID: deliveryID, Data: rawBody,
		}, nil
	default:
		return Event{}, fmt.Errorf("%w: slack event.type=%s", ErrUnsupportedEvent, typ)
	}
	channel := jsonString(ev, "channel")
	if channel == "" {
		channel = jsonString(jsonMap(ev["item"]), "channel")
	}
	return Event{
		Source: "slack", Provider: "slack", EventKind: "slack." + canonical,
		Action: typ, DeliveryID: deliveryID, Data: rawBody,
		Thread: &ReplyTarget{
			Source: "slack", Kind: "thread", Channel: channel,
			ThreadTS: jsonString(ev, "thread_ts"), TeamID: jsonString(obj, "team_id"),
		},
	}, nil
}

// Reply posts a redacted message back to the originating Slack channel/thread.
func (a *SlackAdapter) Reply(ctx context.Context, t ReplyTarget, m OutboundMessage) (string, error) {
	if t.Channel == "" {
		return "", fmt.Errorf("invalid slack reply target: %+v", t)
	}
	token := resolveOutboundToken(ctx, a.outbound, t.WorkspaceID, "slack", t.TeamID, "AEGIS_SLACK_BOT_TOKEN")
	if token == "" {
		return "", ErrOutboundUnconfigured
	}
	body, _ := RedactOutbound(m.Body)
	payload := map[string]any{"channel": t.Channel, "text": body}
	if t.ThreadTS != "" {
		payload["thread_ts"] = t.ThreadTS
	}
	base := "https://slack.com/api/chat.postMessage"
	if a.outbound != nil && a.outbound.BaseURL != "" {
		base = a.outbound.BaseURL
	}
	resp, err := a.outbound.Do(ctx, http.MethodPost, base, token, payload, "", "", m.Headers)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", &HTTPStatusError{Status: resp.StatusCode}
	}
	var out struct {
		OK      bool   `json:"ok"`
		TS      string `json:"ts"`
		Error   string `json:"error"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return "", err
	}
	if !out.OK {
		return "", fmt.Errorf("slack reply error: %s", out.Error)
	}
	return out.TS, nil
}
