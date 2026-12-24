package cluster

import "sync"

// F17-Δ10 #85: Ephemeral VM asleep / wake-pairing resume record.

type VMWakePairing struct {
	VMID      string `json:"vm_id"`
	SessionID string `json:"session_id"`
	Asleep    bool   `json:"asleep"`
}

type VMWakeRegistry struct {
	mu   sync.RWMutex
	recs map[string]VMWakePairing
}

func NewVMWakeRegistry() *VMWakeRegistry {
	return &VMWakeRegistry{recs: map[string]VMWakePairing{}}
}

func (r *VMWakeRegistry) Set(p VMWakePairing) {
	r.mu.Lock()
	r.recs[p.VMID] = p
	r.mu.Unlock()
}

func (r *VMWakeRegistry) Get(vmID string) (VMWakePairing, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	p, ok := r.recs[vmID]
	return p, ok
}
