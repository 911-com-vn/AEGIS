package integration

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
)

// TeamsAdapter handles Microsoft Teams outgoing webhooks and replies (D19.9 DLP).
type TeamsAdapter struct {
	outbound   *OutboundHTTP
	webhookURL string
}

func (a *TeamsAdapter) Source() string { return "teams" }

func (a *TeamsAdapter) Verify(headers http.Header, rawBody []byte, secret []byte) bool {
	if len(secret) == 0 {
		return false
	}
	auth := strings.TrimSpace(headers.Get("Authorization"))
	b64 := strings.TrimPrefix(auth, "HMAC ")
	if b64 == auth || b64 == "" {
		return false
	}
	mac := hmac.New(sha256.New, secret)
	_, _ = mac.Write(rawBody)
	want := base64.StdEncoding.EncodeToString(mac.Sum(nil))
	return hmac.Equal([]byte(b64), []byte(want))
}

func (a *TeamsAdapter) Normalize(rawBody []byte) (Event, error) {
	var obj map[string]any
	if err := json.Unmarshal(rawBody, &obj); err != nil {
		return Event{}, fmt.Errorf("%w: invalid json", ErrUnsupportedEvent)
	}
	ch := jsonMap(obj["channelData"])
	team := jsonMap(ch["team"])
	return Event{
		Source:     "teams",
		Provider:   "teams",
		EventKind:  "teams.message",
		DeliveryID: jsonString(obj, "id"),
		Data:       append(json.RawMessage(nil), rawBody...),
		Thread: &ReplyTarget{
			Source:   "teams",
			Kind:     "thread",
			TeamID:   jsonString(team, "id"),
			Channel:  jsonString(obj, "channelId"),
			ThreadTS: jsonString(obj, "id"),
		},
	}, nil
}

func (a *TeamsAdapter) Reply(ctx context.Context, t ReplyTarget, m OutboundMessage) (string, error) {
	targetURL := firstNonEmpty(a.webhookURL, envToken("AEGIS_TEAMS_WEBHOOK_URL"))
	if targetURL == "" {
		return "", ErrOutboundUnconfigured
	}
	resp, err := a.outbound.Do(ctx, http.MethodPost, targetURL, "", map[string]any{"text": m.Body}, m.Headers[HeaderWorkItem], m.Headers[HeaderAuthorityChainHash], nil)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode >= 300 {
		return "", fmt.Errorf("teams reply http %d", resp.StatusCode)
	}
	return "teams:" + t.ThreadTS, nil
}
