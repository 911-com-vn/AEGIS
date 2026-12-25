package approval

import (
    "bytes"
    "context"
    "crypto/hmac"
    "crypto/sha256"
    "encoding/hex"
    "encoding/json"
    "errors"
    "io"
    "log"
    "net/http"
    "net/smtp"
    "time"

    "github.com/aegis/aegis/internal/automation"
    "github.com/aegis/aegis/internal/cluster"
)

// Notifier dispatches an approval event to one or more channels.
type Notifier interface {
    Send(ctx context.Context, workspaceID, eventType string, body []byte) error
}

// WebhookNotifier signs and POSTs payloads to a per-workspace URL.
type WebhookNotifier struct {
    secret []byte
    urls   map[string]string
    client *http.Client
}

func NewWebhookNotifier(secret []byte, urls map[string]string) *WebhookNotifier {
    return &WebhookNotifier{secret: secret, urls: urls, client: &http.Client{Timeout: 10 * time.Second}}
}

func (w *WebhookNotifier) Send(ctx context.Context, wsID, eventType string, body []byte) error {
    url, ok := w.urls[wsID]
    if !ok {
        return errors.New("notifier: no webhook URL for workspace " + wsID)
    }
    payloadBytes := body
    if eventType == "slack.card" || len(body) > MaxSlackTextChars {
        var cardMeta struct {
            Title     string `json:"title"`
            Summary   string `json:"summary"`
            ActionURL string `json:"action_url"`
            Blocks    int    `json:"blocks"`
        }
        if json.Unmarshal(body, &cardMeta) == nil && (cardMeta.Title != "" || len(body) > MaxSlackTextChars) {
            chunks, push := FormatOutboundCard(cardMeta.Title, cardMeta.Summary, cardMeta.ActionURL, cardMeta.Blocks)
            if enriched, merr := json.Marshal(map[string]any{
                "event":           eventType,
                "fallback_chunks": chunks,
                "push":            push,
            }); merr == nil {
                payloadBytes = enriched
            }
        }
    }
    req, err := http.NewRequestWithContext(ctx, "POST", url, bytes.NewReader(payloadBytes))
    if err != nil {
        return err
    }
    req.Header.Set("Content-Type", "application/json")
    req.Header.Set("X-AEGIS-Signature", "v1="+w.Sign(payloadBytes))
    req.Header.Set("X-AEGIS-Event", eventType)
    resp, err := w.client.Do(req)
    if err != nil {
        return err
    }
    defer resp.Body.Close()
    _, _ = io.Copy(io.Discard, resp.Body)
    return nil
}

func (w *WebhookNotifier) Sign(body []byte) string {
    mac := hmac.New(sha256.New, w.secret)
    mac.Write(body)
    return "v1=" + hex.EncodeToString(mac.Sum(nil))
}

type WebhookVerifier struct{ secret []byte }

func NewWebhookVerifier(secret []byte) *WebhookVerifier { return &WebhookVerifier{secret: secret} }

func (v *WebhookVerifier) Sign(body []byte) string {
    mac := hmac.New(sha256.New, v.secret)
    mac.Write(body)
    return "v1=" + hex.EncodeToString(mac.Sum(nil))
}

func (v *WebhookVerifier) Verify(body []byte, header string) bool {
    expected := v.Sign(body)
    return hmac.Equal([]byte(expected), []byte(header))
}

type EmailNotifier struct{ smtpURL string }

func NewEmailNotifier(smtpURL string) *EmailNotifier { return &EmailNotifier{smtpURL: smtpURL} }

func (e *EmailNotifier) Send(_ context.Context, wsID, eventType string, body []byte) error {
    if e.smtpURL == "" {
        log.Printf("notifier: dev mode, would send email: %s", string(body))
        return nil
    }
    return smtp.SendMail(e.smtpURL, nil, "noreply@aegis.local", []string{"approver@aegis.local"}, body)
}

// FormatOutboundCard formats a notification payload enforcing Slack card
// limits (#63), plain-text card fallback (#65), safe code-fence chunking
// (#382), and cross-platform push contract (#158).
func FormatOutboundCard(title, summary, actionURL string, blocks int) ([]string, cluster.PushNotification) {
	text := FormatCardPlainFallback(title, summary, actionURL)
	if err := ValidateSlackCard(blocks, len(text)); err != nil {
		text = FormatCardPlainFallback(title, "See console for details", actionURL)
	}
	chunks := automation.ChunkMessageSafe(text, 1900)
	push := cluster.PushNotification{
		Target:   "web",
		Title:    title,
		Body:     summary,
		DeepLink: actionURL,
	}
	return chunks, push
}

// SendStatusWebhook delivers a standardized status-transition webhook (#69).
func (w *WebhookNotifier) SendStatusWebhook(ctx context.Context, wsID, component, status, detail string) error {
	if w == nil {
		return nil
	}
	payload := BuildStatusWebhook("status.changed", component, status, detail, time.Now().UTC())
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	return w.Send(ctx, wsID, payload.Event, body)
}
