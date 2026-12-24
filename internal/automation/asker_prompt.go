package automation

import "fmt"

// F17-Δ8 #64: Normalized connector asker context (Orca `connector-asker-prompt.ts`).

type AskerContext struct {
	Channel   string `json:"channel"`
	Place     string `json:"place"`
	SenderID  string `json:"sender_id"`
	SenderName string `json:"sender_name,omitempty"`
	CanMutate bool   `json:"can_mutate"`
}

func FormatConnectorAskerContext(a AskerContext) string {
	who := a.SenderName
	if who == "" {
		who = a.SenderID
	}
	perm := "read-only"
	if a.CanMutate {
		perm = "approval-gated-write"
	}
	return fmt.Sprintf("[source=%s place=%s asker=%s permission=%s]", a.Channel, a.Place, who, perm)
}
