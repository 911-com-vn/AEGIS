package router

import (
	"sort"
	"sync"
)

// F17-Δ7 #47: Per-agent MCP access store (mirrors OpenBot `mcp-access-store.ts`).

type MCPAgentGrant struct {
	AgentID    string `json:"agent_id"`
	ServerName string `json:"server_name"`
	Allowed    bool   `json:"allowed"`
}

type MCPAccessStore struct {
	mu     sync.RWMutex
	grants map[string]map[string]bool // agentID -> serverName -> allowed
	onSet  func(agentID, serverName string, allowed bool) error
}

func NewMCPAccessStore() *MCPAccessStore {
	return &MCPAccessStore{grants: map[string]map[string]bool{}}
}

// SetPersistence attaches an optional durability callback (e.g. Postgres 0024 mcp_agent_grants).
func (s *MCPAccessStore) SetPersistence(onSet func(agentID, serverName string, allowed bool) error) {
	s.mu.Lock()
	s.onSet = onSet
	s.mu.Unlock()
}

// Hydrate loads an existing grant into memory without triggering persistence callbacks.
func (s *MCPAccessStore) Hydrate(agentID, serverName string, allowed bool) {
	if agentID == "" || serverName == "" {
		return
	}
	s.mu.Lock()
	if s.grants[agentID] == nil {
		s.grants[agentID] = map[string]bool{}
	}
	s.grants[agentID][serverName] = allowed
	s.mu.Unlock()
}

func (s *MCPAccessStore) Set(agentID, serverName string, allowed bool) {
	s.mu.Lock()
	if s.grants[agentID] == nil {
		s.grants[agentID] = map[string]bool{}
	}
	s.grants[agentID][serverName] = allowed
	cb := s.onSet
	s.mu.Unlock()
	if cb != nil {
		_ = cb(agentID, serverName, allowed)
	}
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

// ListAll returns all configured grants sorted by agent_id, server_name.
func (s *MCPAccessStore) ListAll() []MCPAgentGrant {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]MCPAgentGrant, 0)
	for agentID, servers := range s.grants {
		for serverName, allowed := range servers {
			out = append(out, MCPAgentGrant{
				AgentID:    agentID,
				ServerName: serverName,
				Allowed:    allowed,
			})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].AgentID != out[j].AgentID {
			return out[i].AgentID < out[j].AgentID
		}
		return out[i].ServerName < out[j].ServerName
	})
	return out
}
