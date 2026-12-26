package router

import (
	"errors"
	"strings"
	"sync"
)

// ErrInvalidNotificationLevel is returned when an operator sets a notification
// level outside the migration 0026 CHECK constraint ('all', 'mentions', 'muted').
var ErrInvalidNotificationLevel = errors.New("level must be one of: all, mentions, muted")

// F17-Δ19 #300: Per-agent notification level store (all | mentions | muted)
// backed in Postgres by migration 0026 `agent_notification_levels`.
type AgentNotificationLevelStore struct {
	mu     sync.RWMutex
	levels map[string]string
}

func NewAgentNotificationLevelStore() *AgentNotificationLevelStore {
	return &AgentNotificationLevelStore{levels: make(map[string]string)}
}

// ParseNotificationLevel strictly validates level against ('all', 'mentions', 'muted').
func ParseNotificationLevel(level string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(level)) {
	case "all":
		return "all", true
	case "mentions":
		return "mentions", true
	case "muted":
		return "muted", true
	default:
		return "", false
	}
}

func normalizeNotificationLevel(level string) string {
	if n, ok := ParseNotificationLevel(level); ok {
		return n
	}
	return "all"
}

func (s *AgentNotificationLevelStore) Get(agentID string) string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if v, ok := s.levels[agentID]; ok {
		return v
	}
	return "all"
}

func (s *AgentNotificationLevelStore) Set(agentID, level string) string {
	n := normalizeNotificationLevel(level)
	s.mu.Lock()
	s.levels[agentID] = n
	s.mu.Unlock()
	return n
}

// SetStrict validates level against ('all', 'mentions', 'muted') before storing.
func (s *AgentNotificationLevelStore) SetStrict(agentID, level string) (string, error) {
	n, ok := ParseNotificationLevel(level)
	if !ok {
		return "", ErrInvalidNotificationLevel
	}
	s.mu.Lock()
	s.levels[agentID] = n
	s.mu.Unlock()
	return n, nil
}
