package approval

import (
    "bytes"
    "context"
    "crypto/hmac"
    "crypto/sha256"
    "encoding/hex"
    "errors"
    "io"
    "log"
    "net/http"
    "net/smtp"
    "time"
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
    req, err := http.NewRequestWithContext(ctx, "POST", url, bytes.NewReader(body))
    if err != nil {
        return err
    }
    req.Header.Set("Content-Type", "application/json")
    req.Header.Set("X-AEGIS-Signature", "v1="+w.Sign(body))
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
