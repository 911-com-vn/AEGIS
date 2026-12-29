package router

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// DF-03: Per-job reverse tunnel registry paired with a 128-bit tunnel_id and
// 256-bit local tunnel_token stored ONLY as a SHA-256 hash in RAM and in a
// 0600 file protected per-job by Landlock --ro-file (inspired by Dify tunnel.go).

const (
	HeaderJobTunnelToken     = "X-Aegis-Tunnel-Token"
	DefaultTunnelGraceWindow = 30 * time.Second
	DefaultTunnelPendingWait = 5 * time.Second
)

var (
	ErrJobTunnelNotFound     = errors.New("tunnel_not_found")
	ErrJobTunnelDisconnected = errors.New("tunnel_disconnected")
)

type JobTunnel struct {
	ID        string
	TokenPath string
	tokenHash [32]byte
	createdAt time.Time
	closed    bool
}

// JobTunnelManager allocates and authenticates per-job tunnel tokens without
// ever exposing raw token values over REST responses.
type JobTunnelManager struct {
	mu      sync.RWMutex
	baseDir string
	tunnels map[string]*JobTunnel
}

func NewJobTunnelManager(baseDir string) *JobTunnelManager {
	return &JobTunnelManager{
		baseDir: baseDir,
		tunnels: map[string]*JobTunnel{},
	}
}

// Create generates a new 128-bit tunnel_id and 256-bit token, writes the token
// exclusively to <baseDir>/<tunnel_id>/token (mode 0600), and returns only the
// public tunnel_id and token file path (never the raw token string).
func (m *JobTunnelManager) Create() (tunnelID, tokenPath string, err error) {
	var idBytes [16]byte
	var tokBytes [32]byte
	if _, err := rand.Read(idBytes[:]); err != nil {
		return "", "", err
	}
	if _, err := rand.Read(tokBytes[:]); err != nil {
		return "", "", err
	}
	tunnelID = "tun_" + hex.EncodeToString(idBytes[:])
	rawToken := hex.EncodeToString(tokBytes[:])
	hash := sha256.Sum256([]byte(rawToken))

	dir := filepath.Join(m.baseDir, tunnelID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", "", err
	}
	tokenPath = filepath.Join(dir, "token")
	if err := os.WriteFile(tokenPath, []byte(rawToken), 0o600); err != nil {
		return "", "", err
	}

	m.mu.Lock()
	m.tunnels[tunnelID] = &JobTunnel{
		ID:        tunnelID,
		TokenPath: tokenPath,
		tokenHash: hash,
		createdAt: time.Now().UTC(),
	}
	m.mu.Unlock()
	return tunnelID, tokenPath, nil
}

// AuthenticateAndStrip validates HeaderJobTunnelToken in constant time and
// unconditionally removes the token header before forwarding upstream.
func (m *JobTunnelManager) AuthenticateAndStrip(tunnelID string, hdr http.Header) error {
	presented := hdr.Get(HeaderJobTunnelToken)
	hdr.Del(HeaderJobTunnelToken) // ALWAYS strip unconditionally
	if presented == "" {
		return ErrJobTunnelNotFound
	}
	m.mu.RLock()
	t, ok := m.tunnels[tunnelID]
	m.mu.RUnlock()
	if !ok || t.closed {
		return ErrJobTunnelNotFound
	}
	gotHash := sha256.Sum256([]byte(presented))
	if subtle.ConstantTimeCompare(gotHash[:], t.tokenHash[:]) != 1 {
		return ErrJobTunnelNotFound
	}
	return nil
}

// Close idempotently revokes the tunnel and deletes its token directory.
func (m *JobTunnelManager) Close(tunnelID string) {
	m.mu.Lock()
	t, ok := m.tunnels[tunnelID]
	if ok {
		t.closed = true
		delete(m.tunnels, tunnelID)
	}
	m.mu.Unlock()
	if ok && t.TokenPath != "" {
		_ = os.RemoveAll(filepath.Dir(t.TokenPath))
	}
}
