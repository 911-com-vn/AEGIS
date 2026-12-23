package integration

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
)

// CustomAdapter handles webhooks/<name>.yaml sources without hardcoding a
// provider. Custom webhooks never receive outbound replies.
type CustomAdapter struct {
	name     string
	scheme   string
	cfg      CustomWebhookConfig
	outbound *OutboundHTTP
}

func (a *CustomAdapter) Source() string { return a.name }

// Scheme exposes the resolved signature scheme for the route verifier.
func (a *CustomAdapter) Scheme() string { return a.scheme }

// Config exposes the webhooks/<name>.yaml config.
func (a *CustomAdapter) Config() CustomWebhookConfig { return a.cfg }

func (a *CustomAdapter) Verify(headers http.Header, rawBody []byte, secret []byte) bool {
	v, err := NewVerifier(a.scheme, secret)
	if err != nil {
		return false
	}
	return v.Verify(headers, rawBody, nil) == nil
}

func (a *CustomAdapter) Normalize(rawBody []byte) (Event, error) {
	var obj map[string]any
	if err := json.Unmarshal(rawBody, &obj); err != nil {
		return Event{}, fmt.Errorf("%w: invalid json", ErrUnsupportedEvent)
	}
	deliveryID := jsonString(obj, "delivery_id")
	if deliveryID == "" {
		deliveryID = jsonString(obj, "deliveryId")
	}
	if deliveryID == "" {
		deliveryID = jsonString(obj, "webhookId")
	}
	return Event{
		Source: a.name, Provider: "webhook", EventKind: "webhook.received",
		Action: "received", DeliveryID: deliveryID, Data: rawBody,
		WebhookName: a.name,
	}, nil
}

// Custom webhooks have no reply channel; return an explicit error so the
// outbox marks the reply skipped/failed rather than silently pretending.
func (a *CustomAdapter) Reply(context.Context, ReplyTarget, OutboundMessage) (string, error) {
	return "", fmt.Errorf("custom webhook %s does not support replies", a.name)
}
