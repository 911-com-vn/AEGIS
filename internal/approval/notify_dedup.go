package approval

import "sync"

// F17-Δ10 #94: Away-state & deduplicated notification registry.

type NotificationRegistry struct {
	mu        sync.Mutex
	announced map[string]bool
}

func NewNotificationRegistry() *NotificationRegistry {
	return &NotificationRegistry{announced: map[string]bool{}}
}

func (r *NotificationRegistry) ShouldNotify(id string, userAway bool) bool {
	if !userAway || id == "" {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.announced[id] {
		return false
	}
	r.announced[id] = true
	return true
}
