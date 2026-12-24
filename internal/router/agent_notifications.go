package router

import (
	"strings"
	"sync"
)

// F17-Δ19 #300: Per-agent notification level store (all | mentions | muted)
// backed in Postgres by migration 0026 `agent_notification_levels`.
type AgentNotificationLevelStore struct {
	mu     sync.RWMutex
	levels map[string]string
}

func NewAgentNotificationLevelStore() *AgentNotificationLevelStore {
	return &AgentNotificationLevelStore{levels: make(map[string]string)}
}

func normalizeNotificationLevel(level string) string {
	switch strings.ToLower(strings.TrimSpace(level)) {
	case "mentions":
		return "mentions"
	case "muted":
		return "muted"
	default:
		return "all"
	}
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
