package cluster

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"sync"
	"time"
)

// F17-Δ21 #311: Atomic snapshot envelope with SHA-256 integrity check.
type ChecksummedSnapshot struct {
	Payload []byte `json:"payload"`
	SHA256  string `json:"sha256"`
}

func WrapSnapshotChecksum(payload []byte) ChecksummedSnapshot {
	sum := sha256.Sum256(payload)
	return ChecksummedSnapshot{Payload: payload, SHA256: hex.EncodeToString(sum[:])}
}

func VerifySnapshotChecksum(s ChecksummedSnapshot) bool {
	sum := sha256.Sum256(s.Payload)
	return hex.EncodeToString(sum[:]) == s.SHA256
}

// F17-Δ21 #312: Closed-tab/closed-run write fence rejecting stale late writes.
type ClosedRunWriteFence struct {
	mu     sync.RWMutex
	closed map[string]bool
}

func NewClosedRunWriteFence() *ClosedRunWriteFence {
	return &ClosedRunWriteFence{closed: make(map[string]bool)}
}

func (f *ClosedRunWriteFence) Close(id string) {
	f.mu.Lock()
	f.closed[id] = true
	f.mu.Unlock()
}

func (f *ClosedRunWriteFence) AllowWrite(id string) bool {
	f.mu.RLock()
	defer f.mu.RUnlock()
	return !f.closed[id]
}

// F17-Δ21 #313: Save domains partitioning.
var SaveDomains = []string{"settings", "layout", "session", "credentials"}

// F17-Δ21 #315: Request write scope guard.
func ValidateWriteScope(fields []string, allowed map[string]bool) error {
	for _, f := range fields {
		if !allowed[f] {
			return errors.New("field outside request write scope: " + f)
		}
	}
	return nil
}

// F17-Δ21 #322: Serve readiness phase tracker.
type ReadinessState struct {
	PortOpen     bool `json:"port_open"`
	TunnelReady  bool `json:"tunnel_ready"`
	PairingReady bool `json:"pairing_ready"`
}

func (r ReadinessState) Ready() bool {
	return r.PortOpen && r.TunnelReady
}

// F17-Δ21 #330: Unified execution-host dispatch mode resolver.
func ResolveExecutionHost(labels []string) string {
	for _, l := range labels {
		switch l {
		case "docker":
			return "docker"
		case "wsl":
			return "wsl"
		case "ssh":
			return "ssh"
		}
	}
	return "local"
}

// F17-Δ21 #351: Single-flight quit attempt coordinator.
type QuitCoordinator struct {
	mu       sync.Mutex
	draining bool
}

func (q *QuitCoordinator) Begin() bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.draining {
		return false
	}
	q.draining = true
	return true
}

// F17-Δ21 #381: Messaging idempotency key store with TTL.
type IdempotencyStore struct {
	mu   sync.Mutex
	seen map[string]time.Time
}

func NewIdempotencyStore() *IdempotencyStore {
	return &IdempotencyStore{seen: make(map[string]time.Time)}
}

func (s *IdempotencyStore) Claim(key string, now time.Time, ttl time.Duration) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if exp, ok := s.seen[key]; ok && now.Before(exp) {
		return false
	}
	s.seen[key] = now.Add(ttl)
	return true
}
