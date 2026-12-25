package router

import "sync"

// F17-Δ7 #47: Per-agent MCP access store (mirrors OpenBot `mcp-access-store.ts`).

type MCPAccessStore struct {
	mu     sync.RWMutex
	grants map[string]map[string]bool // agentID -> serverName -> allowed
}

func NewMCPAccessStore() *MCPAccessStore {
	return &MCPAccessStore{grants: map[string]map[string]bool{}}
}

func (s *MCPAccessStore) Set(agentID, serverName string, allowed bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.grants[agentID] == nil {
		s.grants[agentID] = map[string]bool{}
	}
	s.grants[agentID][serverName] = allowed
}

func (s *MCPAccessStore) Allowed(agentID, serverName string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if m, ok := s.grants[agentID]; ok {
		return m[serverName]
	}
	return false
}

// CheckExplicit reports (allowed, configured) for (agentID, serverName).
// Absent entries return (false, false) so unconfigured agents are not blocked
// by default until an explicit grant/deny row is recorded.
func (s *MCPAccessStore) CheckExplicit(agentID, serverName string) (bool, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if m, ok := s.grants[agentID]; ok {
		v, exists := m[serverName]
		return v, exists
	}
	return false, false
}
