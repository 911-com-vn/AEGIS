package approval

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
)

// F17-Δ6 #22: Schema-versioned per-agent auto-approve policy store
// (adapted from OpenBot `approval-automation-store.ts`).
// Fails closed to DENY_ALL on corrupt files and denies while an agent is being deleted.

type AutomationPreference struct {
	Version              int             `json:"version"`
	DefaultAutoApprove   bool            `json:"default_auto_approve"`
	AutoApproveOverrides map[string]bool `json:"auto_approve_overrides"`
}

func denyAllPref() AutomationPreference {
	return AutomationPreference{Version: 3, DefaultAutoApprove: false, AutoApproveOverrides: map[string]bool{}}
}

type AutomationPolicyStore struct {
	mu       sync.RWMutex
	path     string
	pref     AutomationPreference
	deleting map[string]bool
}

func NewAutomationPolicyStore(path string) *AutomationPolicyStore {
	s := &AutomationPolicyStore{
		path:     path,
		pref:     denyAllPref(),
		deleting: map[string]bool{},
	}
	if path != "" {
		if raw, err := os.ReadFile(path); err == nil {
			var p AutomationPreference
			if err := json.Unmarshal(raw, &p); err == nil && p.Version == 3 {
				if p.AutoApproveOverrides == nil {
					p.AutoApproveOverrides = map[string]bool{}
				}
				s.pref = p
			} else {
				s.pref = denyAllPref()
			}
		}
	}
	return s
}

func (s *AutomationPolicyStore) SetAgentAutoApprove(agentID string, allow bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pref.AutoApproveOverrides == nil {
		s.pref.AutoApproveOverrides = map[string]bool{}
	}
	s.pref.AutoApproveOverrides[agentID] = allow
	return s.saveLocked()
}

func (s *AutomationPolicyStore) MarkDeleting(agentID string, deleting bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if deleting {
		s.deleting[agentID] = true
	} else {
		delete(s.deleting, agentID)
	}
}

func (s *AutomationPolicyStore) AutoApproves(agentID string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.deleting[agentID] {
		return false
	}
	if v, ok := s.pref.AutoApproveOverrides[agentID]; ok {
		return v
	}
	return s.pref.DefaultAutoApprove
}

func (s *AutomationPolicyStore) saveLocked() error {
	if s.path == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(s.pref, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}
