package audit

import (
	"sync"
	"time"
)

// F17-Δ21 #366: Bounded forensic auth event journal (OpenBot auth-event-journal.ts).
type AuthEvent struct {
	EventType   string    `json:"event_type"`
	PrincipalID string    `json:"principal_id"`
	Outcome     string    `json:"outcome"`
	Reason      string    `json:"reason,omitempty"`
	At          time.Time `json:"at"`
}

type AuthEventJournal struct {
	mu     sync.Mutex
	events []AuthEvent
	max    int
}

func NewAuthEventJournal(max int) *AuthEventJournal {
	if max <= 0 {
		max = 256
	}
	return &AuthEventJournal{max: max}
}

func (j *AuthEventJournal) Record(ev AuthEvent) {
	if ev.At.IsZero() {
		ev.At = time.Now().UTC()
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	j.events = append(j.events, ev)
	if len(j.events) > j.max {
		j.events = j.events[len(j.events)-j.max:]
	}
}

func (j *AuthEventJournal) Snapshot() []AuthEvent {
	j.mu.Lock()
	defer j.mu.Unlock()
	out := make([]AuthEvent, len(j.events))
	copy(out, j.events)
	return out
}
