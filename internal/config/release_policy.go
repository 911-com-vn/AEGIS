package config

import "sync"

// F17-Δ9 #46: Remote release asset emergency revocation policy.

type ReleaseAssetPolicy struct {
	mu      sync.RWMutex
	revoked map[string]string // "name@version" -> reason
}

func NewReleaseAssetPolicy() *ReleaseAssetPolicy {
	return &ReleaseAssetPolicy{revoked: map[string]string{}}
}

func (p *ReleaseAssetPolicy) Revoke(asset, version, reason string) {
	p.mu.Lock()
	p.revoked[asset+"@"+version] = reason
	p.mu.Unlock()
}

func (p *ReleaseAssetPolicy) IsAllowed(asset, version string) (bool, string) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	if reason, bad := p.revoked[asset+"@"+version]; bad {
		return false, reason
	}
	return true, ""
}
