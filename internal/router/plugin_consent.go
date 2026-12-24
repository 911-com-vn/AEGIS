package router

import "sync"

// F17-Δ9 #56: Explicit consent gate required before activating a plugin.

type PluginConsentStore struct {
	mu      sync.RWMutex
	granted map[string]string // pluginID -> version
}

func NewPluginConsentStore() *PluginConsentStore {
	return &PluginConsentStore{granted: map[string]string{}}
}

func (s *PluginConsentStore) Grant(pluginID, version string) {
	s.mu.Lock()
	s.granted[pluginID] = version
	s.mu.Unlock()
}

func (s *PluginConsentStore) CanActivate(pluginID, version string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.granted[pluginID] == version
}
