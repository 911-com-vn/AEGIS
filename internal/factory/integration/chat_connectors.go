package integration

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"strings"
)

// ChatConnectorCommand is the normalized command extracted from an inbound
// Telegram, Discord, or Email connector webhook (#20).
type ChatConnectorCommand struct {
	Provider    string `json:"provider"` // telegram | discord | email
	ChannelID   string `json:"channel_id"`
	SenderID    string `json:"sender_id"`
	Action      string `json:"action"` // dispatch | approve | deny | message
	ApprovalID  string `json:"approval_id,omitempty"`
	Text        string `json:"text"`
}

// VerifyChatConnectorSignature authenticates inbound chat connector webhooks:
//   - telegram: constant-time compare of X-Telegram-Bot-Api-Secret-Token
//   - discord/email: HMAC-SHA256 hex in X-AEGIS-Signature over rawBody
func VerifyChatConnectorSignature(provider string, headers http.Header, rawBody, secret []byte) bool {
	if len(secret) == 0 {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case "telegram":
		got := strings.TrimSpace(headers.Get("X-Telegram-Bot-Api-Secret-Token"))
		return hmac.Equal([]byte(got), secret)
	case "discord", "email":
		got := strings.TrimPrefix(strings.TrimSpace(headers.Get("X-AEGIS-Signature")), "sha256=")
		mac := hmac.New(sha256.New, secret)
		mac.Write(rawBody)
		want := hex.EncodeToString(mac.Sum(nil))
		return hmac.Equal([]byte(strings.ToLower(got)), []byte(want))
	default:
		return false
	}
}

// ParseChatConnectorCommand parses operator slash commands from a chat message:
//   - "/approve apr_123 ..." -> action="approve", approval_id="apr_123"
//   - "/deny apr_123 ..."    -> action="deny", approval_id="apr_123"
//   - "/dispatch ..."        -> action="dispatch"
//   - anything else          -> action="message"
func ParseChatConnectorCommand(provider, channelID, senderID, text string) ChatConnectorCommand {
	trimmed := strings.TrimSpace(text)
	cmd := ChatConnectorCommand{
		Provider:  strings.ToLower(strings.TrimSpace(provider)),
		ChannelID: strings.TrimSpace(channelID),
		SenderID:  strings.TrimSpace(senderID),
		Action:    "message",
		Text:      trimmed,
	}
	fields := strings.Fields(trimmed)
	if len(fields) == 0 {
		return cmd
	}
	switch strings.ToLower(fields[0]) {
	case "/approve":
		if len(fields) >= 2 {
			cmd.Action = "approve"
			cmd.ApprovalID = fields[1]
			cmd.Text = strings.TrimSpace(strings.TrimPrefix(trimmed, fields[0]+" "+fields[1]))
		}
	case "/deny":
		if len(fields) >= 2 {
			cmd.Action = "deny"
			cmd.ApprovalID = fields[1]
			cmd.Text = strings.TrimSpace(strings.TrimPrefix(trimmed, fields[0]+" "+fields[1]))
		}
	case "/dispatch":
		cmd.Action = "dispatch"
		cmd.Text = strings.TrimSpace(strings.TrimPrefix(trimmed, fields[0]))
	}
	return cmd
}
