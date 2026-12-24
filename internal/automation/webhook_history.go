package automation

import (
	"sync"
	"time"
)

// F17-Δ8 #62: Bounded webhook call inspection & outcome history
// (adapted from Orca `webhook-call-inspection.ts`).

type WebhookCallRecord struct {
	CallID     string    `json:"call_id"`
	RuleID     string    `json:"rule_id"`
	Source     string    `json:"source"`
	Outcome    string    `json:"outcome"` // accepted | skipped | failed
	SkipReason string    `json:"skip_reason,omitempty"`
	ReceivedAt time.Time `json:"received_at"`
}

type WebhookCallHistory struct {
	mu      sync.RWMutex
	maxKeep int
	items   []WebhookCallRecord
}

func NewWebhookCallHistory(maxKeep int) *WebhookCallHistory {
	if maxKeep <= 0 {
		maxKeep = 200
	}
	return &WebhookCallHistory{maxKeep: maxKeep}
}

func (h *WebhookCallHistory) Record(rec WebhookCallRecord) {
	if rec.ReceivedAt.IsZero() {
		rec.ReceivedAt = time.Now().UTC()
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.items = append(h.items, rec)
	if len(h.items) > h.maxKeep {
		h.items = h.items[len(h.items)-h.maxKeep:]
	}
}

func (h *WebhookCallHistory) List(ruleID string) []WebhookCallRecord {
	h.mu.RLock()
	defer h.mu.RUnlock()
	var out []WebhookCallRecord
	for i := len(h.items) - 1; i >= 0; i-- {
		if ruleID == "" || h.items[i].RuleID == ruleID {
			out = append(out, h.items[i])
		}
	}
	return out
}
