package approval

import "time"

// F17-Δ9 #69: Outbound status-webhook payload contract.

type StatusWebhookPayload struct {
	Event     string    `json:"event"`
	Component string    `json:"component"`
	Status    string    `json:"status"`
	Detail    string    `json:"detail,omitempty"`
	Timestamp time.Time `json:"timestamp"`
}

func BuildStatusWebhook(event, component, status, detail string, now time.Time) StatusWebhookPayload {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	return StatusWebhookPayload{Event: event, Component: component, Status: status, Detail: detail, Timestamp: now}
}
